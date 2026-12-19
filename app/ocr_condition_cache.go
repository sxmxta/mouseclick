package app

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"sync"
)

// 连点 OCR 停止条件的图片指纹与内存 LRU 缓存。
//
// 指纹唯一标识一张截图：版本 + 区域 ID + 宽高 + 连续灰度像素 SHA-256。
// 缓存只在本次连点运行内有效，容量 8 张，停止/重新开始时清空。
const (
	ocrCondCacheSize          = 8
	ocrCondFingerprintVersion = "mouseclick-ocr-condition-v1"
)

// ocrConditionCached 是某张图的一次 OCR 结果（原始行 + 重建后的视觉行）。
// 规则评估每次现场执行，规则配置在本次运行内保持不变。
type ocrConditionCached struct {
	raw   []OCRLine
	lines []ocrVisualLine
}

// ocrConditionCache 是容量固定的简单 LRU（切片保存顺序，0 为最近使用）。
type ocrConditionCache struct {
	mu      sync.Mutex
	limit   int
	entries []ocrConditionCacheEntry
}

type ocrConditionCacheEntry struct {
	key string
	val ocrConditionCached
}

func newOCRConditionCache() *ocrConditionCache {
	return &ocrConditionCache{limit: ocrCondCacheSize}
}

func (c *ocrConditionCache) effectiveLimit() int {
	if c == nil || c.limit <= 0 {
		return ocrCondCacheSize
	}
	return c.limit
}

func (c *ocrConditionCache) get(key string) (ocrConditionCached, bool) {
	if c == nil || key == "" {
		return ocrConditionCached{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.entries {
		if c.entries[i].key == key {
			entry := c.entries[i]
			copy(c.entries[1:i+1], c.entries[:i])
			c.entries[0] = entry
			return entry.val, true
		}
	}
	return ocrConditionCached{}, false
}

func (c *ocrConditionCache) put(key string, val ocrConditionCached) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	limit := c.effectiveLimit()
	for i := range c.entries {
		if c.entries[i].key == key {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			break
		}
	}
	c.entries = append([]ocrConditionCacheEntry{{key: key, val: val}}, c.entries...)
	if len(c.entries) > limit {
		c.entries = c.entries[:limit]
	}
}

func (c *ocrConditionCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

func (c *ocrConditionCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *ocrConditionCache) keys() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.entries))
	for i, e := range c.entries {
		out[i] = e.key
	}
	return out
}

func ocrFingerprintWriteString(h hash.Hash, s string) {
	var l [4]byte
	binary.LittleEndian.PutUint32(l[:], uint32(len(s)))
	_, _ = h.Write(l[:])
	_, _ = h.Write([]byte(s))
}

// ocrConditionFingerprint 计算「版本 + 区域 ID + 宽高 + 灰度像素」的指纹。
func ocrConditionFingerprint(regionID string, shot *verifyShot) string {
	if shot == nil {
		return ""
	}
	h := sha256.New()
	ocrFingerprintWriteString(h, ocrCondFingerprintVersion)
	ocrFingerprintWriteString(h, regionID)
	var dims [8]byte
	binary.LittleEndian.PutUint32(dims[0:4], uint32(shot.w))
	binary.LittleEndian.PutUint32(dims[4:8], uint32(shot.h))
	_, _ = h.Write(dims[:])
	_, _ = h.Write(shot.pix)
	return hex.EncodeToString(h.Sum(nil))
}
