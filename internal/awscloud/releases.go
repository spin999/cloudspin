package awscloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const (
	sharedCache    = "public, max-age=31536000, immutable"
	releaseCache   = "no-cache"
	releaseMeta    = "getspin-release"
	maxManifest    = 16 << 20
	uploadParallel = 8
)

var (
	pathStyle bool
	listPage  int32
)

type Releases struct{}

var _ engine.ReleaseStore = Releases{}

type bucket struct {
	client *s3.Client
	name   string
	login  login
}

type object struct {
	key          string
	path         string
	size         int64
	checksum     string
	contentType  string
	cacheControl string
	release      string
	body         []byte
}

func openBucket(ctx context.Context, site engine.Site) (bucket, error) {
	name, region := site.Outputs["bucket"], site.Outputs["region"]
	if name == "" || region == "" {
		return bucket{}, domain.Errorf(domain.CodeInvalidInput, "The site has no bucket or region output. Run getspin deploy to finish the setup.")
	}
	cfg, l, _, err := loadConfig(ctx, region)
	if err != nil {
		return bucket{}, err
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = pathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return bucket{client: client, name: name, login: l}, nil
}

func manifestKey(id domain.ReleaseID) string { return "manifests/" + string(id) + ".json" }

func (Releases) Upload(ctx context.Context, site engine.Site, id domain.ReleaseID, files engine.ArtifactFiles, progress func(uploaded, total int64)) error {
	if !id.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "The release ID must look like rel_...")
	}
	if err := files.Manifest.Validate().Err(domain.CodeInvalidInput, "The artifact manifest"); err != nil {
		return err
	}
	manifest, err := json.Marshal(files.Manifest)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(files.Dir)
	if err != nil {
		return &domain.Error{Code: domain.CodeUploadFailed, Message: "The build files cannot be read.", Err: err}
	}
	defer root.Close()
	b, err := openBucket(ctx, site)
	if err != nil {
		return err
	}

	var shared, own []object
	for _, f := range files.Manifest.Files {
		sum, _ := hex.DecodeString(f.SHA256)
		o := object{path: f.Path, size: f.Size, checksum: base64.StdEncoding.EncodeToString(sum), contentType: f.ContentType}
		if f.Immutable {
			o.key, o.cacheControl = "shared/"+f.Path, sharedCache
			shared = append(shared, o)
			continue
		}
		o.key, o.cacheControl, o.release = "releases/"+string(id)+"/"+f.Path, releaseCache, string(id)
		own = append(own, o)
	}
	sum := sha256Base64(manifest)
	last := object{key: manifestKey(id), size: int64(len(manifest)), checksum: sum, contentType: "application/json", cacheControl: releaseCache, body: manifest}

	p := &tally{total: files.Manifest.TotalSize + last.size, report: progress}
	for _, batch := range [][]object{shared, own, {last}} {
		if err := b.putAll(ctx, root, batch, p); err != nil {
			return err
		}
	}
	return nil
}

type tally struct {
	mu       sync.Mutex
	uploaded int64
	total    int64
	report   func(uploaded, total int64)
}

func (t *tally) add(n int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.uploaded += n
	if t.report != nil {
		t.report(t.uploaded, t.total)
	}
}

func (b bucket) putAll(ctx context.Context, root *os.Root, objects []object, p *tally) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
		slots = make(chan struct{}, uploadParallel)
	)
	for _, o := range objects {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := b.put(ctx, root, o); err != nil {
				once.Do(func() { first = err; cancel() })
				return
			}
			p.add(o.size)
		})
	}
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

func (b bucket) put(ctx context.Context, root *os.Root, o object) error {
	body, err := o.open(root)
	if err != nil {
		return err
	}
	defer body.Close()
	input := &s3.PutObjectInput{
		Bucket: aws.String(b.name), Key: aws.String(o.key), Body: body, ContentLength: aws.Int64(o.size),
		ChecksumSHA256: aws.String(o.checksum), ContentType: aws.String(o.contentType),
		CacheControl: aws.String(o.cacheControl), IfNoneMatch: aws.String("*"),
	}
	if o.release != "" {
		input.Metadata = map[string]string{releaseMeta: o.release}
	}
	_, err = b.client.PutObject(ctx, input)
	var api smithy.APIError
	switch {
	case err == nil:
	case errors.As(err, &api) && api.ErrorCode() == "PreconditionFailed":
		if equal, err := b.matches(ctx, o); err != nil || !equal {
			if err != nil {
				return err
			}
			return &domain.Error{
				Code:     domain.CodeUploadFailed,
				Message:  o.key + " already exists in the bucket with different content. getSpin never replaces a published file.",
				NextStep: "Rebuild so the file gets a new name, or deploy as a new release.",
			}
		}
		return nil
	default:
		return b.failed(ctx, domain.CodeUploadFailed, "upload "+o.key+" to the bucket", err)
	}
	equal, err := b.matches(ctx, o)
	if err != nil {
		return err
	}
	if !equal {
		return &domain.Error{Code: domain.CodeUploadFailed, Message: o.key + " did not arrive in the bucket as sent."}
	}
	return nil
}

type closer struct{ io.ReadSeeker }

func (closer) Close() error { return nil }

func (o object) open(root *os.Root) (io.ReadSeekCloser, error) {
	if o.body != nil {
		return closer{bytes.NewReader(o.body)}, nil
	}
	file, err := root.Open(o.path)
	if err != nil {
		return nil, &domain.Error{Code: domain.CodeUploadFailed, Message: o.path + " cannot be read from the build.", Err: err}
	}
	info, err := file.Stat()
	if err != nil || info.Size() != o.size {
		file.Close()
		return nil, &domain.Error{Code: domain.CodeUploadFailed, Message: o.path + " changed after the build. Build again before deploying.", Err: err}
	}
	return file, nil
}

func (b bucket) matches(ctx context.Context, o object) (bool, error) {
	head, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(b.name), Key: aws.String(o.key), ChecksumMode: types.ChecksumModeEnabled})
	if err != nil {
		return false, b.failed(ctx, domain.CodeUploadFailed, "check "+o.key+" in the bucket", err)
	}
	return aws.ToString(head.ChecksumSHA256) == o.checksum &&
		aws.ToString(head.ContentType) == o.contentType &&
		aws.ToString(head.CacheControl) == o.cacheControl &&
		head.Metadata[releaseMeta] == o.release, nil
}

func (Releases) Manifest(ctx context.Context, site engine.Site, id domain.ReleaseID) (domain.ArtifactManifest, error) {
	if !id.Valid() {
		return domain.ArtifactManifest{}, domain.Errorf(domain.CodeInvalidInput, "The release ID must look like rel_...")
	}
	b, err := openBucket(ctx, site)
	if err != nil {
		return domain.ArtifactManifest{}, err
	}
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(b.name), Key: aws.String(manifestKey(id))})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return domain.ArtifactManifest{}, &domain.Error{Code: domain.CodeNotFound, Message: "Release " + string(id) + " has no manifest in the bucket, so it is not complete."}
	}
	if err != nil {
		return domain.ArtifactManifest{}, b.failed(ctx, domain.CodeRemoteUnreachable, "read the manifest of "+string(id)+" from the bucket", err)
	}
	defer out.Body.Close()
	var m domain.ArtifactManifest
	if err := json.UnmarshalRead(io.LimitReader(out.Body, maxManifest), &m, json.RejectUnknownMembers(true)); err != nil {
		if ctx.Err() != nil {
			return domain.ArtifactManifest{}, ctx.Err()
		}
		return domain.ArtifactManifest{}, corruptManifest(id, err)
	}
	if issues := m.Validate(); len(issues) > 0 {
		return domain.ArtifactManifest{}, corruptManifest(id, errors.New(issues.String()))
	}
	return m, nil
}

func corruptManifest(id domain.ReleaseID, err error) error {
	return &domain.Error{Code: domain.CodeStateInvalid, Message: "The manifest of release " + string(id) + " in the bucket is damaged.", Err: err}
}

func (Releases) Releases(ctx context.Context, site engine.Site) ([]domain.ReleaseID, error) {
	b, err := openBucket(ctx, site)
	if err != nil {
		return nil, err
	}
	input := &s3.ListObjectsV2Input{Bucket: aws.String(b.name), Prefix: aws.String("manifests/")}
	if listPage > 0 {
		input.MaxKeys = aws.Int32(listPage)
	}
	var ids []domain.ReleaseID
	pages := s3.NewListObjectsV2Paginator(b.client, input)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, b.failed(ctx, domain.CodeRemoteUnreachable, "list the releases in the bucket", err)
		}
		for _, o := range page.Contents {
			name, ok := strings.CutSuffix(strings.TrimPrefix(aws.ToString(o.Key), "manifests/"), ".json")
			if id := domain.ReleaseID(name); ok && id.Valid() {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (b bucket) failed(ctx context.Context, code domain.ErrorCode, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return awsFailed(b.login, code, "Could not "+what+".", err)
}

func sha256Base64(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (Releases) Delete(ctx context.Context, site engine.Site, id domain.ReleaseID, keep []domain.ArtifactManifest) error {
	if !id.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "The release ID must look like rel_...")
	}
	manifest, err := Releases{}.Manifest(ctx, site, id)
	if err != nil && !domain.HasCode(err, domain.CodeNotFound) {
		return err
	}
	b, err := openBucket(ctx, site)
	if err != nil {
		return err
	}
	inUse := map[string]bool{}
	for _, m := range keep {
		for _, f := range m.Files {
			inUse[f.Path] = true
		}
	}
	var keys []string
	for _, f := range manifest.Files {
		if f.Immutable && !inUse[f.Path] {
			keys = append(keys, "shared/"+f.Path)
		}
	}
	pages := s3.NewListObjectsV2Paginator(b.client, &s3.ListObjectsV2Input{Bucket: aws.String(b.name), Prefix: aws.String("releases/" + string(id) + "/")})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return b.failed(ctx, domain.CodeRemoteUnreachable, "list the files of "+string(id), err)
		}
		for _, o := range page.Contents {
			keys = append(keys, aws.ToString(o.Key))
		}
	}
	for _, key := range append(keys, manifestKey(id)) {
		if _, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b.name), Key: aws.String(key)}); err != nil {
			return b.failed(ctx, domain.CodeUploadFailed, "delete "+key, err)
		}
	}
	return nil
}
