package dashboard

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"getspin/internal/answer"
	"getspin/internal/domain"
)

const (
	// DefaultPort spells SPIN on a phone keypad.
	DefaultPort = 7746
	// portsToTry is how many ports are tried when the default one is taken.
	portsToTry = 10

	idleLimit    = time.Hour
	startLimit   = 8 * time.Second
	stopLimit    = 5 * time.Second
	healthLimit  = time.Second
	pollInterval = 50 * time.Millisecond

	infoFile = "dashboard.json"
	lockFile = "dashboard.lock"
	logFile  = "dashboard.log"
	linkFile = "dashboard.html"
)

// Control starts, finds and stops the one dashboard of this user.
type Control struct {
	// Dir is the private folder for the dashboard's own files.
	Dir string
	// Sources is called when the dashboard starts to serve.
	Sources func() ([]Source, error)
	// Answers passes answers on to waiting processes.
	Answers answer.Desk
	Version string
	// Executable is the getspin program, which runs again in the background.
	Executable string
}

// info is saved so that later commands can find the dashboard. The key stays the same,
// so that open pages keep working after a restart.
type info struct {
	Key  string `json:"key"`
	Port int    `json:"port"`
}

func (i info) url() string { return fmt.Sprintf("http://localhost:%d/#key=%s", i.Port, i.Key) }

// Start returns the address of the dashboard, and starts it in the background when it is
// not running. A port of 0 means any. The address contains the key: only show it to the
// developer.
func (c Control) Start(ctx context.Context, port int) (address string, started bool, err error) {
	saved, _, err := c.load()
	if err != nil {
		return "", false, err
	}
	if build, running := c.ask(ctx, saved); running {
		if build == c.build() && (port == 0 || port == saved.Port) {
			return saved.url(), false, nil
		}
		// An older version, or another port.
		if _, err := c.Stop(ctx); err != nil {
			return "", false, err
		}
	}
	if port != 0 {
		listeners, err := listen(port)
		if err != nil {
			return "", false, portTaken(port, err)
		}
		closeAll(listeners)
	}
	if err := c.launch(port); err != nil {
		return "", false, err
	}
	address, err = c.awaitStart(ctx)
	return address, err == nil, err
}

// awaitStart waits until the dashboard answers and returns its address.
func (c Control) awaitStart(ctx context.Context) (string, error) {
	deadline := time.Now().Add(startLimit)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if address, ok := c.runningAddress(ctx); ok {
			return address, nil
		}
		time.Sleep(pollInterval)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", &domain.Error{
		Code: domain.CodeInternal, Message: "The dashboard did not start.",
		NextStep: "See " + filepath.Join(c.Dir, logFile) + " for the reason.",
	}
}

func (c Control) runningAddress(ctx context.Context) (string, bool) {
	saved, found, err := c.load()
	if err != nil || !found {
		return "", false
	}
	_, running := c.ask(ctx, saved)
	return saved.url(), running
}

// launch runs "getspin dashboard serve" so that it outlives this process.
func (c Control) launch(port int) error {
	log, err := os.OpenFile(filepath.Join(c.Dir, logFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return cannot("write the dashboard's log", err)
	}
	defer log.Close()
	cmd := exec.Command(c.Executable, "dashboard", "serve", "--port", strconv.Itoa(port))
	cmd.Dir, cmd.Stdout, cmd.Stderr = c.Dir, log, log
	// It needs no cloud credentials or other secrets from the environment.
	for _, name := range []string{"HOME", "USER", "PATH", "TMPDIR", "LANG", "XDG_CACHE_HOME", "GETSPIN_DEBUG"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return cannot("start the dashboard", err)
	}
	// Collects the exit status if it ends before this process does.
	go func() { _ = cmd.Wait() }()
	return nil
}

// Stop ends the dashboard. It returns false when none was running.
func (c Control) Stop(ctx context.Context) (bool, error) {
	saved, found, err := c.load()
	if err != nil || !found {
		return false, err
	}
	if _, running := c.ask(ctx, saved); !running {
		return false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, saved.endpoint("/api/stop"), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+saved.Key)
	res, err := client.Do(req)
	if err != nil {
		return false, cannot("reach the dashboard", err)
	}
	res.Body.Close()
	deadline := time.Now().Add(stopLimit)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		// The lock is free only once the process has let go of its port.
		if lock, err := c.lock(); err == nil {
			lock.Close()
			return true, nil
		}
		time.Sleep(pollInterval)
	}
	return false, &domain.Error{Code: domain.CodeInternal, Message: "The dashboard did not stop.", NextStep: "Try again."}
}

// Serve runs the dashboard in this process until ctx ends or somebody stops it. It
// returns at once when another process already serves it.
func (c Control) Serve(ctx context.Context, port int) error {
	saved, _, err := c.load()
	if err != nil {
		return err
	}
	lock, err := c.lock()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return cannot("lock the dashboard", err)
	}
	defer lock.Close()
	sources, err := c.Sources()
	if err != nil {
		return err
	}
	listeners, port, err := choosePort(port)
	if err != nil {
		return err
	}
	defer closeAll(listeners)
	if saved.Key == "" {
		saved.Key = rand.Text()
	}
	saved.Port = port
	if err := c.save(saved); err != nil {
		return err
	}
	s := &server{key: saved.Key, build: c.build(), version: c.Version, port: port, records: &records{sources: sources, answers: c.Answers, open: map[string]opened{}}}
	return s.serve(ctx, listeners, idleLimit)
}

func choosePort(port int) ([]net.Listener, int, error) {
	if port != 0 {
		listeners, err := listen(port)
		if err != nil {
			return nil, 0, portTaken(port, err)
		}
		return listeners, port, nil
	}
	var last error
	for port := DefaultPort; port < DefaultPort+portsToTry; port++ {
		listeners, err := listen(port)
		if err == nil {
			return listeners, port, nil
		}
		last = err
	}
	return nil, 0, portTaken(DefaultPort, last)
}

// listen opens the port for this computer only. A browser may take localhost to mean
// either address, so both must belong to getSpin.
func listen(port int) ([]net.Listener, error) {
	first, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	second, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if errors.Is(err, syscall.EADDRINUSE) {
		first.Close()
		return nil, err
	}
	if err != nil {
		// This computer has no IPv6.
		return []net.Listener{first}, nil
	}
	return []net.Listener{first, second}, nil
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		l.Close()
	}
}

func portTaken(port int, err error) error {
	return &domain.Error{
		Code: domain.CodeInvalidInput, Message: fmt.Sprintf("Port %d cannot be used, probably because another program has it.", port),
		NextStep: "Choose another one with getspin dashboard --port <number>.", Err: err,
	}
}

func cannot(what string, err error) error {
	return &domain.Error{Code: domain.CodeInternal, Message: "Cannot " + what + ".", Err: err}
}

// build changes when getSpin is upgraded or built again.
func (c Control) build() string {
	file, err := os.Stat(c.Executable)
	if err != nil {
		return c.Version
	}
	return fmt.Sprintf("%s %d %d", c.Version, file.ModTime().UnixNano(), file.Size())
}

var client = &http.Client{
	Timeout:       healthLimit,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (i info) endpoint(path string) string {
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(i.Port)) + path
}

// ask reports whether the saved dashboard is running, and which build it is.
func (c Control) ask(ctx context.Context, saved info) (build string, running bool) {
	if saved.Key == "" || saved.Port == 0 {
		return "", false
	}
	nonce := rand.Text()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, saved.endpoint("/api/health?nonce="+url.QueryEscape(nonce)), nil)
	if err != nil {
		return "", false
	}
	res, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer res.Body.Close()
	var answer healthAnswer
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil || json.Unmarshal(body, &answer) != nil || !hmac.Equal([]byte(answer.Proof), []byte(proof(saved.Key, nonce))) {
		return "", false
	}
	return answer.Build, true
}

func (c Control) lock() (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(c.Dir, lockFile), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (c Control) load() (info, bool, error) {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return info{}, false, cannot("create "+c.Dir, err)
	}
	name := filepath.Join(c.Dir, infoFile)
	file, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return info{}, false, nil
	}
	if err != nil {
		return info{}, false, cannot("read "+name, err)
	}
	// Somebody else may know the key in such a file, so a new one is made.
	if !file.Mode().IsRegular() || file.Mode().Perm()&0o077 != 0 {
		return info{}, false, nil
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return info{}, false, cannot("read "+name, err)
	}
	var i info
	if json.Unmarshal(data, &i) != nil {
		return info{}, false, nil
	}
	return i, true, nil
}

func (c Control) save(i info) error {
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	return c.write(infoFile, data)
}

// WriteLink saves a page that leads to the dashboard, and returns its path.
func (c Control) WriteLink(address string) (string, error) {
	text := `<!doctype html><meta http-equiv="refresh" content="0;url=` + html.EscapeString(address) + `"><title>getSpin</title>`
	return filepath.Join(c.Dir, linkFile), c.write(linkFile, []byte(text))
}

// write replaces a file that only this user can read.
func (c Control) write(name string, data []byte) error {
	f, err := os.CreateTemp(c.Dir, name+"-")
	if err != nil {
		return cannot("save the dashboard's address", err)
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(c.Dir, name))
	}
	if err != nil {
		return cannot("save the dashboard's address", err)
	}
	return nil
}
