package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/maphash"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cacheKey struct {
	hash         string
	size         int
	defaultParam string
	rating       string
	initials     string
	name         string
	format       string
}

type cacheItem struct {
	data        []byte
	contentType string
	contentLen  string
	etag        string
	updatedAt   time.Time
	expiresAt   time.Time
	isDefault   bool
}

type lruNode struct {
	prev *lruNode
	next *lruNode
	key  cacheKey
	item cacheItem
}

type cacheShard struct {
	mu          sync.Mutex
	items       map[cacheKey]*lruNode
	root        lruNode
	curBytes    int
	maxEntries  int
	maxBytes    int
	maxItemSize int
}

type shardedCache struct {
	seed   maphash.Seed
	shards [numCacheShards]cacheShard
}

type ldapSnapshot struct {
	entries   map[string]avatar
	updatedAt time.Time
}

const (
	numCacheShards         = 16
	shardMask              = numCacheShards - 1
	sizeBytesLen           = 4
	kibibyte               = 1024
	mebibyte               = 1024 * kibibyte
	defaultCacheMaxEntries = 4096
	defaultCacheMaxBytes   = 64 * mebibyte
	defaultMaxItemBytes    = 4 * mebibyte
	rawAvatarKeySize       = -1
	etagPrefixBytes        = 16
	sfDecimalBase          = 10
	sfIntBufLen            = 20
	sfKeyOverhead          = 32
)

func (k cacheKey) singleflightKey() string {
	var (
		b      strings.Builder
		numBuf [sfIntBufLen]byte
	)

	b.Grow(len(k.hash) + len(k.defaultParam) + len(k.rating) + len(k.initials) +
		len(k.name) + len(k.format) + sfKeyOverhead)
	appendLengthPrefixed(&b, k.hash)
	_, _ = b.Write(strconv.AppendInt(numBuf[:0], int64(k.size), sfDecimalBase))
	_ = b.WriteByte('|')
	appendLengthPrefixed(&b, k.defaultParam)
	appendLengthPrefixed(&b, k.rating)
	appendLengthPrefixed(&b, k.initials)
	appendLengthPrefixed(&b, k.name)
	appendLengthPrefixed(&b, k.format)

	return b.String()
}

func newShardedCache(maxEntries, maxBytes, maxItemBytes int) *shardedCache {
	entriesPerShard := max(1, maxEntries/numCacheShards)
	bytesPerShard := max(1, maxBytes/numCacheShards)

	c := &shardedCache{
		seed: maphash.MakeSeed(),
	}
	for i := range c.shards {
		s := &c.shards[i]
		s.items = make(map[cacheKey]*lruNode)
		s.root.next = &s.root
		s.root.prev = &s.root
		s.maxEntries = entriesPerShard
		s.maxBytes = bytesPerShard
		s.maxItemSize = maxItemBytes
	}

	return c
}

func (c *shardedCache) shardFor(key cacheKey) *cacheShard {
	var h maphash.Hash
	h.SetSeed(c.seed)
	writeKeyField(&h, key.hash)

	var sizeBuf [sizeBytesLen]byte
	binary.LittleEndian.PutUint32(sizeBuf[:], uint32(key.size)) // #nosec G115
	_, _ = h.Write(sizeBuf[:])

	writeKeyField(&h, key.defaultParam)
	writeKeyField(&h, key.rating)
	writeKeyField(&h, key.initials)
	writeKeyField(&h, key.name)
	writeKeyField(&h, key.format)

	return &c.shards[h.Sum64()&shardMask]
}

func (c *shardedCache) get(key cacheKey, now time.Time) (cacheItem, bool) {
	return c.shardFor(key).get(key, now)
}

func (c *shardedCache) set(key cacheKey, item cacheItem) {
	c.shardFor(key).set(key, item)
}

func (c *shardedCache) delete(key cacheKey) {
	c.shardFor(key).delete(key)
}

func (c *shardedCache) deleteByHash(hash string) {
	for i := range c.shards {
		c.shards[i].deleteByHash(hash)
	}
}

func (c *shardedCache) purgeExpired(now time.Time) {
	for i := range c.shards {
		c.shards[i].purgeExpired(now)
	}
}

func (c *shardedCache) clear() {
	for i := range c.shards {
		c.shards[i].clear()
	}
}

func (c *shardedCache) reconfigure(maxEntries, maxBytes, maxItemBytes int) {
	entriesPerShard := max(1, maxEntries/numCacheShards)
	bytesPerShard := max(1, maxBytes/numCacheShards)

	for i := range c.shards {
		c.shards[i].reconfigure(entriesPerShard, bytesPerShard, maxItemBytes)
	}
}

func (c *shardedCache) stats() (int, int) {
	totalEntries := 0
	totalBytes := 0
	for i := range c.shards {
		e, b := c.shards[i].stats()
		totalEntries += e
		totalBytes += b
	}

	return totalEntries, totalBytes
}

func (s *cacheShard) unlink(n *lruNode) {
	n.prev.next = n.next
	n.next.prev = n.prev
	n.prev = nil
	n.next = nil
}

func (s *cacheShard) pushFront(n *lruNode) {
	n.next = s.root.next
	n.prev = &s.root
	s.root.next.prev = n
	s.root.next = n
}

func (s *cacheShard) removeNode(n *lruNode) {
	s.unlink(n)
	delete(s.items, n.key)
	s.curBytes -= entryBytes(n.key, n.item)
	n.key = cacheKey{}
	n.item = cacheItem{}
}

func (s *cacheShard) evictExpiredLocked(now time.Time) {
	for node := s.root.prev; node != &s.root; {
		prev := node.prev
		if !now.Before(node.item.expiresAt) {
			s.removeNode(node)
		}

		node = prev
	}
}

func (s *cacheShard) get(key cacheKey, now time.Time) (cacheItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.items[key]
	if !ok {
		return cacheItem{}, false
	}

	if !now.Before(node.item.expiresAt) {
		s.removeNode(node)

		return cacheItem{}, false
	}

	s.unlink(node)
	s.pushFront(node)

	return node.item, true
}

func (s *cacheShard) set(key cacheKey, item cacheItem) {
	itemSize := entryBytes(key, item)
	if itemSize > s.maxItemSize || itemSize > s.maxBytes {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.items[key]; ok {
		s.curBytes += itemSize - entryBytes(existing.key, existing.item)
		existing.item = item
		s.unlink(existing)
		s.pushFront(existing)
	} else {
		storedKey := cloneCacheKey(key)
		node := &lruNode{key: storedKey, item: item}
		s.items[storedKey] = node
		s.pushFront(node)
		s.curBytes += itemSize
	}

	if (len(s.items) > s.maxEntries || s.curBytes > s.maxBytes) && !item.updatedAt.IsZero() {
		s.evictExpiredLocked(item.updatedAt)
	}

	for len(s.items) > s.maxEntries || s.curBytes > s.maxBytes {
		s.removeNode(s.root.prev)
	}
}

func (s *cacheShard) delete(key cacheKey) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if node, ok := s.items[key]; ok {
		s.removeNode(node)
	}
}

func (s *cacheShard) deleteByHash(hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for k, node := range s.items {
		if k.hash == hash {
			s.removeNode(node)
		}
	}
}

func (s *cacheShard) purgeExpired(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.items) > 0 {
		s.evictExpiredLocked(now)
	}
}

func (s *cacheShard) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.items = make(map[cacheKey]*lruNode)
	s.root.next = &s.root
	s.root.prev = &s.root
	s.curBytes = 0
}

func (s *cacheShard) reconfigure(maxEntries, maxBytes, maxItemBytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.maxEntries = maxEntries
	s.maxBytes = maxBytes
	s.maxItemSize = maxItemBytes

	for len(s.items) > s.maxEntries || s.curBytes > s.maxBytes {
		s.removeNode(s.root.prev)
	}
}

func (s *cacheShard) stats() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.items), s.curBytes
}

func writeKeyField(h *maphash.Hash, s string) {
	_, _ = h.WriteString(s)
	_ = h.WriteByte(0)
}

func appendLengthPrefixed(b *strings.Builder, s string) {
	var numBuf [sfIntBufLen]byte
	_, _ = b.Write(strconv.AppendInt(numBuf[:0], int64(len(s)), sfDecimalBase))
	_ = b.WriteByte(':')
	_, _ = b.WriteString(s)
	_ = b.WriteByte('|')
}

func cloneCacheKey(key cacheKey) cacheKey {
	return cacheKey{
		hash:         strings.Clone(key.hash),
		size:         key.size,
		defaultParam: strings.Clone(key.defaultParam),
		rating:       strings.Clone(key.rating),
		initials:     strings.Clone(key.initials),
		name:         strings.Clone(key.name),
		format:       strings.Clone(key.format),
	}
}

func entryBytes(key cacheKey, item cacheItem) int {
	return len(key.hash) + len(key.defaultParam) + len(key.rating) + len(key.initials) +
		len(key.name) + len(key.format) +
		len(item.data) + len(item.contentType) + len(item.contentLen) + len(item.etag)
}

func computeETag(data []byte) string {
	sum := sha256.Sum256(data)

	return `"` + hex.EncodeToString(sum[:etagPrefixBytes]) + `"`
}

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}

	for part := range strings.SplitSeq(ifNoneMatch, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "*" {
			return true
		}

		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == etag {
			return true
		}
	}

	return false
}
