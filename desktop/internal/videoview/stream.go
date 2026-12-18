package videoview

import (
	"container/list"
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	defaultChunkSize = 512 * 1024
	defaultMaxChunks = 32 // 16 MiB bounded LRU cache per active video preview
	maxInflightFetch = 4
	chunkFetchLimit  = 60 * time.Second
)

// ChunkFetcher fetches a verified chunk starting at byte offset.
type ChunkFetcher func(ctx context.Context, offset int64) ([]byte, error)

type cacheEntry struct {
	offset int64
	data   []byte
}

type chunkCall struct {
	done chan struct{}
	data []byte
	err  error
}

type chunkCache struct {
	size      int64
	chunkSize int64
	maxChunks int
	fetch     ChunkFetcher
	ctx       context.Context
	cancel    context.CancelFunc

	mu       sync.Mutex
	closed   bool
	entries  map[int64]*list.Element
	lru      *list.List
	inflight map[int64]*chunkCall
}

func newChunkCache(parent context.Context, size, chunkSize int64, maxChunks int, fetch ChunkFetcher) *chunkCache {
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}
	if maxChunks <= 0 {
		maxChunks = defaultMaxChunks
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &chunkCache{
		size:      size,
		chunkSize: chunkSize,
		maxChunks: maxChunks,
		fetch:     fetch,
		ctx:       ctx,
		cancel:    cancel,
		entries:   map[int64]*list.Element{},
		lru:       list.New(),
		inflight:  map[int64]*chunkCall{},
	}
}

func (c *chunkCache) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.entries = map[int64]*list.Element{}
	c.lru.Init()
	c.mu.Unlock()
	c.cancel()
}

func (c *chunkCache) getChunk(reqCtx context.Context, chunkOffset int64) ([]byte, error) {
	if chunkOffset < 0 || chunkOffset >= c.size {
		return nil, io.EOF
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, context.Canceled
	}
	if elem, ok := c.entries[chunkOffset]; ok {
		c.lru.MoveToFront(elem)
		data := elem.Value.(*cacheEntry).data
		c.prefetchLocked(chunkOffset + c.chunkSize)
		c.mu.Unlock()
		return data, nil
	}
	call, ok := c.inflight[chunkOffset]
	if !ok {
		call = c.startFetchLocked(chunkOffset)
	}
	c.mu.Unlock()

	select {
	case <-call.done:
		if call.err == nil {
			c.mu.Lock()
			if !c.closed {
				c.prefetchLocked(chunkOffset + c.chunkSize)
			}
			c.mu.Unlock()
		}
		return call.data, call.err
	case <-reqCtx.Done():
		return nil, reqCtx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
}

func (c *chunkCache) prefetchLocked(nextOffset int64) {
	if c.closed || nextOffset < 0 || nextOffset >= c.size {
		return
	}
	if _, ok := c.entries[nextOffset]; ok {
		return
	}
	if _, ok := c.inflight[nextOffset]; ok {
		return
	}
	if len(c.inflight) >= maxInflightFetch {
		return
	}
	c.startFetchLocked(nextOffset)
}

func (c *chunkCache) startFetchLocked(chunkOffset int64) *chunkCall {
	call := &chunkCall{done: make(chan struct{})}
	c.inflight[chunkOffset] = call
	go func() {
		fetchCtx, cancel := context.WithTimeout(c.ctx, chunkFetchLimit)
		data, err := c.fetch(fetchCtx, chunkOffset)
		cancel()

		expected := min(c.chunkSize, c.size-chunkOffset)
		if err == nil && int64(len(data)) != expected {
			err = io.ErrUnexpectedEOF
		}

		c.mu.Lock()
		delete(c.inflight, chunkOffset)
		if err == nil && !c.closed {
			if existing, ok := c.entries[chunkOffset]; ok {
				existing.Value.(*cacheEntry).data = data
				c.lru.MoveToFront(existing)
			} else {
				elem := c.lru.PushFront(&cacheEntry{offset: chunkOffset, data: data})
				c.entries[chunkOffset] = elem
				for c.lru.Len() > c.maxChunks {
					oldest := c.lru.Back()
					if oldest == nil {
						break
					}
					c.lru.Remove(oldest)
					delete(c.entries, oldest.Value.(*cacheEntry).offset)
				}
			}
		}
		call.data, call.err = data, err
		close(call.done)
		c.mu.Unlock()
	}()
	return call
}

func (c *chunkCache) newReader(ctx context.Context) *streamReader {
	if ctx == nil {
		ctx = context.Background()
	}
	return &streamReader{cache: c, ctx: ctx}
}

type streamReader struct {
	cache *chunkCache
	ctx   context.Context
	pos   int64
}

func (r *streamReader) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = r.pos + offset
	case io.SeekEnd:
		target = r.cache.size + offset
	default:
		return 0, errors.New("videoview: invalid seek whence")
	}
	if target < 0 {
		return 0, errors.New("videoview: negative seek position")
	}
	r.pos = target
	return target, nil
}

func (r *streamReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos >= r.cache.size {
		return 0, io.EOF
	}
	chunkOffset := (r.pos / r.cache.chunkSize) * r.cache.chunkSize
	inner := int(r.pos - chunkOffset)
	chunk, err := r.cache.getChunk(r.ctx, chunkOffset)
	if err != nil {
		return 0, err
	}
	if inner >= len(chunk) {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, chunk[inner:])
	r.pos += int64(n)
	return n, nil
}
