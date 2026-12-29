package awscloud

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	kvs "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
)

type kvsFake struct {
	mu      sync.Mutex
	value   string
	etag    int
	calls   []string
	deny    bool
	present bool
}

func fakeKVS(t *testing.T) *kvsFake {
	t.Helper()
	staticKeys(t)
	f := &kvsFake{etag: 1}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL", "http://kvs.test")
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	address := server.Listener.Addr().String()
	kvsOptions = func(o *kvs.Options) {
		o.HTTPClient = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}}}
	}
	t.Cleanup(func() { kvsOptions = nil })
	return f
}

func (f *kvsFake) set(value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.value, f.present = value, true
	f.etag++
}

func (f *kvsFake) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func kvsError(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Amzn-Errortype", kind)
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"__type":%q,"Message":%q}`, kind, message)
}

func (f *kvsFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deny {
		kvsError(w, http.StatusForbidden, "AccessDeniedException", "denied")
		return
	}
	etag := fmt.Sprintf("KV%d", f.etag)
	keyed := strings.HasSuffix(r.URL.Path, "/keys/"+liveKey)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && !keyed:
		f.calls = append(f.calls, "describe")
		w.Header().Set("ETag", etag)
		fmt.Fprintf(w, `{"ItemCount":1,"TotalSizeInBytes":10,"KvsARN":"arn","Created":1,"Status":"READY"}`)
	case r.Method == http.MethodGet:
		f.calls = append(f.calls, "get")
		if !f.present {
			kvsError(w, http.StatusNotFound, "ResourceNotFoundException", "Key not found")
			return
		}
		fmt.Fprintf(w, `{"Key":%q,"Value":%q,"ItemCount":1,"TotalSizeInBytes":10}`, liveKey, f.value)
	case r.Method == http.MethodPut && keyed:
		f.calls = append(f.calls, "put")
		if r.Header.Get("If-Match") != etag {
			kvsError(w, http.StatusConflict, "ValidationException", "Pre-Condition failed during update of Key-Value-Store")
			return
		}
		data, _ := io.ReadAll(r.Body)
		var body struct{ Value string }
		if err := json.Unmarshal(data, &body); err != nil {
			kvsError(w, http.StatusBadRequest, "ValidationException", "bad body")
			return
		}
		f.value, f.present = body.Value, true
		f.etag++
		w.Header().Set("ETag", fmt.Sprintf("KV%d", f.etag))
		fmt.Fprintf(w, `{"ItemCount":1,"TotalSizeInBytes":10}`)
	default:
		kvsError(w, http.StatusBadRequest, "ValidationException", "unexpected "+r.Method)
	}
}
