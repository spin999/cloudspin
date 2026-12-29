package artifact

import (
	"path"
	"regexp"
	"strings"

	"getspin/internal/domain"
)

// contentTypes is fixed, unlike package mime, whose answers depend on the machine.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".json": "application/json", ".webmanifest": "application/manifest+json", ".xml": "application/xml", ".txt": "text/plain; charset=utf-8",
	".md": "text/markdown; charset=utf-8", ".csv": "text/csv; charset=utf-8", ".ics": "text/calendar; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".bmp": "image/bmp",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf", ".eot": "application/vnd.ms-fontobject",
	".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4",
	".pdf": "application/pdf", ".zip": "application/zip", ".gz": "application/gzip", ".wasm": "application/wasm",
}

func contentType(name string) string {
	if known, ok := contentTypes[strings.ToLower(path.Ext(name))]; ok {
		return known
	}
	return "application/octet-stream"
}

// Where each framework writes files whose names contain a hash of their content.
var hashedSources = map[domain.Framework]string{
	domain.FrameworkVite:    `^assets/(?:.*[-.])?([A-Za-z0-9_-]{8})\.[a-z0-9]+$`,
	domain.FrameworkVue:     `^(?:js|css|img|fonts|media)/.*\.([a-f0-9]{8})\.[a-z0-9]+$`,
	domain.FrameworkAngular: `^media/[^/]*[-.]([A-Z0-9]{8}|[a-f0-9]{16,20})\.[a-z0-9]+$`,
	domain.FrameworkNext:    `^_next/static/(?:chunks|css|media)/.*[-.]([a-f0-9]{8,20})\.(?:[a-z]\.)?[a-z0-9]+$`,
}

// angularBundleSource matches names that only the Angular build creates.
const angularBundleSource = `^(?:main|polyfills|styles|scripts|chunk)[-.](?:[A-Z0-9]{8}|[a-f0-9]{16,20})\.(?:js|css)$`

// ordinarySource matches names that look like a word, with or without a number.
const ordinarySource = `^(?:[A-Z]?[a-z_-]+|[A-Z]+|)[0-9]*$`

var (
	hashedFiles   = compileAll(hashedSources)
	angularBundle = regexp.MustCompile(angularBundleSource)
	ordinary      = regexp.MustCompile(ordinarySource)
)

func compileAll(sources map[domain.Framework]string) map[domain.Framework]*regexp.Regexp {
	compiled := make(map[domain.Framework]*regexp.Regexp, len(sources))
	for framework, source := range sources {
		compiled[framework] = regexp.MustCompile(source)
	}
	return compiled
}

type HashRule struct {
	Pattern  string
	Bundle   string
	Ordinary string
}

func ContentHashRule(framework domain.Framework) HashRule {
	rule := HashRule{Pattern: hashedSources[framework], Ordinary: ordinarySource}
	if framework == domain.FrameworkAngular {
		rule.Bundle = angularBundleSource
	}
	return rule
}

// HasContentHash reports whether browsers may keep the file for a long time, because
// changed content would have another name. A wrong yes would leave visitors with an old
// file, and a wrong no only costs some speed, so doubtful names get a no.
func HasContentHash(framework domain.Framework, name string) bool {
	expr, ok := hashedFiles[framework]
	if !ok || strings.HasSuffix(name, ".html") {
		return false
	}
	if framework == domain.FrameworkAngular && angularBundle.MatchString(name) {
		return true
	}
	match := expr.FindStringSubmatch(name)
	return match != nil && !ordinary.MatchString(match[1])
}
