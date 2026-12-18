// Package videoview streams authenticated remote video chunks to an embedded
// untrusted WebView over a loopback HTTP server with full Range support.
package videoview

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

type streamEntry struct {
	mediaType string
	ext       string
	cache     *chunkCache
}

type mediaServer struct {
	mu      sync.RWMutex
	streams map[string]*streamEntry
	ln      net.Listener
	srv     *http.Server
	baseURL string
}

var server = &mediaServer{streams: map[string]*streamEntry{}}

func mediaExtension(mediaType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "video/mp4":
		return ".mp4", true
	case "video/webm":
		return ".webm", true
	case "video/quicktime":
		return ".mov", true
	default:
		return "", false
	}
}

func (s *mediaServer) ensureStarted() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil {
		return s.baseURL, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.ln = ln
	s.srv = srv
	s.baseURL = "http://" + ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	return s.baseURL, nil
}

// Shutdown stops the loopback media server and releases all active streams.
func Shutdown() {
	server.shutdown()
}

func (s *mediaServer) shutdown() {
	s.mu.Lock()
	srv := s.srv
	s.srv = nil
	s.ln = nil
	s.baseURL = ""
	entries := s.streams
	s.streams = map[string]*streamEntry{}
	s.mu.Unlock()

	for _, entry := range entries {
		entry.cache.Close()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
}

func (s *mediaServer) register(token string, entry *streamEntry) {
	s.mu.Lock()
	s.streams[token] = entry
	s.mu.Unlock()
}

func (s *mediaServer) unregister(token string) *streamEntry {
	s.mu.Lock()
	entry := s.streams[token]
	delete(s.streams, token)
	s.mu.Unlock()
	return entry
}

func (s *mediaServer) lookup(token string) (*streamEntry, bool) {
	s.mu.RLock()
	entry, ok := s.streams[token]
	s.mu.RUnlock()
	return entry, ok
}

func (s *mediaServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/v/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	token, tail, ok := strings.Cut(rest, "/")
	if !ok || token == "" {
		http.NotFound(w, r)
		return
	}
	entry, found := s.lookup(token)
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	switch tail {
	case "", "player.html":
		mediaPath := "/v/" + token + "/media" + entry.ext
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; media-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write([]byte(playerHTML(mediaPath, entry.mediaType)))
	case "media" + entry.ext:
		w.Header().Set("Content-Type", entry.mediaType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="video%s"`, entry.ext))
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "video"+entry.ext, time.Time{}, entry.cache.newReader(r.Context()))
	default:
		http.NotFound(w, r)
	}
}

func playerHTML(mediaPath, mediaType string) string {
	return `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<style>
  :root { color-scheme: light dark; }
  html, body {
    margin: 0; padding: 0; width: 100%; height: 100%;
    background: #0e1014; color: #f2f4f8;
    font: 13px/1.5 system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
    overflow: hidden;
  }
  .stage {
    position: relative; width: 100%; height: 100%;
    display: flex; align-items: center; justify-content: center;
  }
  video {
    width: 100%; height: 100%;
    object-fit: contain;
    background: #0e1014;
    outline: none;
  }
  .banner {
    position: absolute; left: 16px; right: 16px; bottom: 56px;
    margin: 0 auto; max-width: 440px; padding: 10px 14px;
    border-radius: 10px; background: rgba(18, 22, 28, 0.88);
    border: 1px solid rgba(255, 255, 255, 0.14);
    text-align: center; pointer-events: none;
    transition: opacity 0.18s ease;
  }
  .banner.hidden { opacity: 0; }
  .banner.error {
    bottom: auto; pointer-events: auto;
    color: #ffd7d7; background: rgba(45, 18, 22, 0.94);
    border-color: rgba(255, 120, 120, 0.35);
  }
</style>
</head>
<body>
<div class="stage">
  <video id="player" controls playsinline preload="metadata" src="` + mediaPath + `"></video>
  <div id="status" class="banner">正在缓冲视频…</div>
</div>
<script>
(function() {
  var v = document.getElementById("player");
  var s = document.getElementById("status");
  function show(text, isErr) {
    s.textContent = text;
    s.className = isErr ? "banner error" : "banner";
  }
  function hide() { s.className = "banner hidden"; }
  v.addEventListener("loadedmetadata", hide);
  v.addEventListener("canplay", hide);
  v.addEventListener("playing", hide);
  v.addEventListener("waiting", function() { show("正在按需缓冲…", false); });
  v.addEventListener("error", function() {
    show("当前系统播放器无法解码或加载此视频（` + mediaType + `），请点击右上角「下载」后用本地播放器打开。", true);
  });
})();
</script>
</body>
</html>`
}

// Viewer owns one streaming video preview WebView and its loopback route.
type Viewer struct {
	Web   *mygo.WebView
	token string
	url   string
	cache *chunkCache
}

// New opens an embedded streaming video player backed by random-access chunk fetches.
func New(parentCtx context.Context, win *mygo.Window, mediaType string, size int64, fetch ChunkFetcher, ready func(error)) (*Viewer, error) {
	ext, ok := mediaExtension(mediaType)
	if !ok || size <= 0 || fetch == nil {
		return nil, errors.New("视频文件格式无效或不支持预览")
	}
	baseURL, err := server.ensureStarted()
	if err != nil {
		return nil, err
	}
	web, err := win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: "#0e1014",
		Page: mygo.PageOptions{
			Untrusted: true,
			Session:   mygo.NewEphemeralSession(),
			DevTools:  mygo.DevToolsDisabled,
		},
	})
	if err != nil {
		return nil, err
	}
	token := rand.Text()
	cache := newChunkCache(parentCtx, size, defaultChunkSize, defaultMaxChunks, fetch)
	server.register(token, &streamEntry{
		mediaType: strings.ToLower(strings.TrimSpace(mediaType)),
		ext:       ext,
		cache:     cache,
	})
	playerURL := baseURL + "/v/" + token + "/"
	v := &Viewer{Web: web, token: token, url: playerURL, cache: cache}
	web.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e.URL != playerURL {
			e.PreventDefault()
		}
	})
	web.Page().OnDidFinishLoad(func() {
		if ready != nil {
			ready(nil)
		}
	})
	web.Page().OnDidFailLoad(func(e *mygo.LoadError) {
		if ready != nil {
			ready(errors.New("视频预览加载失败"))
		}
	})
	if err = web.Page().LoadURL(playerURL); err != nil {
		v.Close()
		return nil, err
	}
	return v, nil
}

// Close revokes the loopback token, cancels active chunk fetches, and destroys the WebView.
func (v *Viewer) Close() {
	if v == nil {
		return
	}
	if entry := server.unregister(v.token); entry != nil {
		entry.cache.Close()
	} else if v.cache != nil {
		v.cache.Close()
	}
	if v.Web != nil {
		v.Web.Destroy()
	}
}

// URL returns the loopback player page URL for diagnostics and testing.
func (v *Viewer) URL() string { return v.url }
