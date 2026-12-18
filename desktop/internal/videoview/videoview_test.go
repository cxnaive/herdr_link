package videoview

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVideoServerRangeStreamingAndTailSeek(t *testing.T) {
	const chunkSize = 64 * 1024
	total := chunkSize*5 + 321 // 5 full chunks + small tail
	video := make([]byte, total)
	for i := range video {
		video[i] = byte((i*17 + 9) & 0xff)
	}
	copy(video[len(video)-16:], []byte("MP4_MOOV_AT_TAIL"))

	var mu sync.Mutex
	fetchedOffsets := []int64{}
	cache := newChunkCache(t.Context(), int64(len(video)), chunkSize, 4, func(ctx context.Context, offset int64) ([]byte, error) {
		mu.Lock()
		fetchedOffsets = append(fetchedOffsets, offset)
		mu.Unlock()
		end := min(offset+chunkSize, int64(len(video)))
		return append([]byte{}, video[offset:end]...), nil
	})
	defer cache.Close()

	srv := &mediaServer{streams: map[string]*streamEntry{
		"tok123": {mediaType: "video/mp4", ext: ".mp4", cache: cache},
	}}

	// 1. Player HTML has strict CSP and video tag.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v/tok123/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<video id="player"`) || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "media-src 'self'") {
		t.Fatalf("player html: status=%d headers=%v body=%q", rec.Code, rec.Header(), rec.Body.String())
	}

	// 2. Tail moov seek fetches ONLY the tail aligned chunk (no middle chunks!).
	tailStart := len(video) - 64
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v/tok123/media.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", tailStart))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("tail seek status = %d", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "video/mp4" || rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("tail headers: %v", rec.Header())
	}
	if !bytes.Equal(rec.Body.Bytes(), video[tailStart:]) {
		t.Fatalf("tail bytes mismatch: got %d want %d", rec.Body.Len(), len(video)-tailStart)
	}
	mu.Lock()
	if len(fetchedOffsets) != 1 || fetchedOffsets[0] != int64(chunkSize*5) {
		t.Fatalf("expected only tail chunk fetch, got %v", fetchedOffsets)
	}
	mu.Unlock()

	// 3. Re-reading the same tail range hits LRU cache (0 new fetches).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v/tok123/media.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", tailStart, len(video)-1))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), video[tailStart:]) {
		t.Fatalf("cached tail read failed: %d", rec.Code)
	}
	mu.Lock()
	if len(fetchedOffsets) != 1 {
		t.Fatalf("expected cache hit, got fetches %v", fetchedOffsets)
	}
	mu.Unlock()

	// 4. Cross-chunk range read (spans chunk 0 and chunk 1) returns exact slice.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v/tok123/media.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", chunkSize-100, chunkSize+199))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), video[chunkSize-100:chunkSize+200]) {
		t.Fatalf("cross-chunk read failed: status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// 5. Invalid range returns 416; unknown token returns 404; POST returns 405.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v/tok123/media.mp4", nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(video)+10))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/v/missing/media.mp4", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v/tok123/media.mp4", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
}

func TestChunkCacheDeduplicatesAndCancelsOnClose(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	cache := newChunkCache(t.Context(), 1024, 512, 4, func(ctx context.Context, offset int64) ([]byte, error) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return bytes.Repeat([]byte("A"), 512), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	// Two concurrent readers on chunk 0 trigger only a single fetch.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := cache.newReader(t.Context())
			buf := make([]byte, 16)
			_, err := io.ReadFull(r, buf)
			errs <- err
		}()
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 deduplicated fetch, got %d", got)
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent read failed: %v", err)
		}
	}

	// Closing cache aborts blocked fetch immediately.
	blockCache := newChunkCache(t.Context(), 1024, 512, 4, func(ctx context.Context, offset int64) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		_, err := blockCache.getChunk(t.Context(), 0)
		done <- err
	}()
	time.Sleep(15 * time.Millisecond)
	blockCache.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation error on close")
		}
	case <-time.After(time.Second):
		t.Fatal("getChunk hung after Close")
	}
}
