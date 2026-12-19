package bridge

import (
	"encoding/base64"
	"unicode/utf8"
)

const OutputPageSize = 32 * 1024

// MaxTailBytes is the maximum tail window accepted by --tail / protocol tail.
const MaxTailBytes = 32768

type outSpan struct {
	start  int64
	end    int64
	stream byte
}

// outputBuffer is a bounded, per-job merged stdout/stderr byte stream with a
// global byte offset cursor. Older bytes are dropped once maxBytes is exceeded.
type outputBuffer struct {
	data      []byte
	spans     []outSpan
	endOffset int64 // total bytes ever appended
	maxBytes  int
	dropped   bool // old bytes trimmed by per-job cap
	evicted   bool // all buffered bytes dropped by global cap
}

func newOutputBuffer(maxBytes int) *outputBuffer {
	if maxBytes <= 0 {
		maxBytes = DefaultOutputPerJob
	}
	return &outputBuffer{maxBytes: maxBytes}
}

func (b *outputBuffer) startOffset() int64 { return b.endOffset - int64(len(b.data)) }

func (b *outputBuffer) truncated() bool { return b.dropped || b.evicted }

// append adds bytes to the merged stream and returns the number of bytes
// dropped from the front because of the per-job cap.
func (b *outputBuffer) append(stream byte, p []byte) (dropped int) {
	if len(p) == 0 {
		return 0
	}
	start := b.endOffset
	b.endOffset += int64(len(p))
	b.data = append(b.data, p...)
	if n := len(b.spans); n > 0 && b.spans[n-1].stream == stream && b.spans[n-1].end == start {
		b.spans[n-1].end = b.endOffset
	} else {
		b.spans = append(b.spans, outSpan{start: start, end: b.endOffset, stream: stream})
	}
	if over := len(b.data) - b.maxBytes; over > 0 {
		dropped = over
		b.dropped = true
		// Copy to a fresh slice so backing memory does not grow unbounded.
		nd := make([]byte, len(b.data)-over)
		copy(nd, b.data[over:])
		b.data = nd
		newStart := b.startOffset()
		kept := b.spans[:0]
		for _, sp := range b.spans {
			if sp.end <= newStart {
				continue
			}
			if sp.start < newStart {
				sp.start = newStart
			}
			kept = append(kept, sp)
		}
		b.spans = kept
	}
	return dropped
}

// dropAll evicts all buffered bytes (global memory cap) while preserving the
// total offset so readers learn the output gap.
func (b *outputBuffer) dropAll() (dropped int) {
	dropped = len(b.data)
	if dropped > 0 || !b.evicted {
		b.evicted = true
	}
	b.data = nil
	b.spans = nil
	return dropped
}

func (b *outputBuffer) buffered() int { return len(b.data) }

// outputPage is one incremental read from the merged stream.
type outputPage struct {
	Stdout        []byte
	Stderr        []byte
	Offset        int64
	NextOffset    int64
	AvailableFrom int64
	TotalEnd      int64
	Truncated     bool
	HasMore       bool
	Gap           bool
}

func (p outputPage) isEmpty() bool {
	return len(p.Stdout) == 0 && len(p.Stderr) == 0
}

func isUTF8Continuation(c byte) bool { return c&0xC0 == 0x80 }

// read returns up to max bytes starting at the global byte offset without
// splitting a UTF-8 rune in the merged stream.
func (b *outputBuffer) read(offset int64, max int) outputPage {
	if max <= 0 {
		max = OutputPageSize
	}
	if max > OutputPageSize {
		max = OutputPageSize
	}
	start := b.startOffset()
	end := b.endOffset
	page := outputPage{
		Offset:        offset,
		AvailableFrom: start,
		TotalEnd:      end,
		Truncated:     b.truncated(),
	}
	if offset < start {
		page.Gap = true
		page.Truncated = true
		page.NextOffset = start
		page.HasMore = end > start
		return page
	}
	if offset > end {
		offset = end
		page.Offset = end
	}
	if offset == end {
		page.NextOffset = end
		return page
	}
	relStart := offset - start
	relEnd := relStart + int64(max)
	if relEnd > int64(len(b.data)) {
		relEnd = int64(len(b.data))
	}
	// Back up to a rune boundary if the cut would split a rune.
	for relEnd > relStart && relEnd < int64(len(b.data)) && isUTF8Continuation(b.data[relEnd]) {
		relEnd--
	}
	// Guarantee forward progress if the limit is smaller than a single rune.
	if relEnd == relStart {
		relEnd = relStart + int64(max)
		if relEnd > int64(len(b.data)) {
			relEnd = int64(len(b.data))
		}
		for relEnd < int64(len(b.data)) && isUTF8Continuation(b.data[relEnd]) {
			relEnd++
		}
	}
	absStart := start + relStart
	absEnd := start + relEnd
	var stdout, stderr []byte
	for _, sp := range b.spans {
		if sp.end <= absStart || sp.start >= absEnd {
			continue
		}
		lo := sp.start
		if lo < absStart {
			lo = absStart
		}
		hi := sp.end
		if hi > absEnd {
			hi = absEnd
		}
		chunk := b.data[lo-start : hi-start]
		if sp.stream == 'e' {
			stderr = append(stderr, chunk...)
		} else {
			stdout = append(stdout, chunk...)
		}
	}
	page.Stdout = stdout
	page.Stderr = stderr
	page.NextOffset = absEnd
	page.HasMore = absEnd < end
	return page
}

// tailPage returns a single page ending at the latest buffered byte, covering
// at most n bytes and starting on a UTF-8 rune boundary so the returned output
// never starts in the middle of a multi-byte rune. HasMore is always false.
func (b *outputBuffer) tailPage(n int) outputPage {
	if n <= 0 {
		n = 1
	}
	if n > MaxTailBytes {
		n = MaxTailBytes
	}
	start := b.startOffset()
	end := b.endOffset
	off := end - int64(n)
	if off < start {
		off = start
	}
	if off < end {
		idx := off - start
		if off == start {
			// Head trimming may leave leading continuation bytes; skip them
			// so the tail starts on a rune boundary.
			for idx < int64(len(b.data)) && isUTF8Continuation(b.data[idx]) {
				idx++
			}
		} else {
			// Back up to the start of the rune containing the cut.
			for idx > 0 && isUTF8Continuation(b.data[idx]) {
				idx--
			}
		}
		// Head trimming may leave orphan UTF-8 continuation bytes at the
		// front of the buffer; if backing up landed on one (idx reached 0),
		// snap forward to the first rune start so the page stays valid UTF-8.
		for idx < int64(len(b.data)) && isUTF8Continuation(b.data[idx]) {
			idx++
		}
		off = start + idx
	}
	// A single page is capped at OutputPageSize; if backing up to a rune
	// boundary pushed the slice past a page, snap forward to a rune start.
	if end-off > OutputPageSize {
		off = end - OutputPageSize
		idx := off - start
		for idx < int64(len(b.data)) && isUTF8Continuation(b.data[idx]) {
			idx++
		}
		off = start + idx
	}
	if off >= end {
		return outputPage{
			Offset:        end,
			NextOffset:    end,
			AvailableFrom: start,
			TotalEnd:      end,
			Truncated:     b.truncated(),
		}
	}
	return b.read(off, int(end-off))
}

// encodeOutput converts raw page bytes into wire strings. Valid UTF-8 is sent
// directly; otherwise both streams are base64-encoded and marked explicitly.
func encodeOutput(stdout, stderr []byte) (string, string, string) {
	if utf8.Valid(stdout) && utf8.Valid(stderr) {
		return string(stdout), string(stderr), ""
	}
	return base64.StdEncoding.EncodeToString(stdout), base64.StdEncoding.EncodeToString(stderr), "base64"
}

// EncodeOutput is the exported form of encodeOutput used by CLI clients.
func EncodeOutput(stdout, stderr []byte) (string, string, string) {
	return encodeOutput(stdout, stderr)
}

// DecodeOutput restores raw bytes from wire strings.
func DecodeOutput(stdout, stderr, encoding string) ([]byte, []byte) {
	if encoding == "base64" {
		o, _ := base64.StdEncoding.DecodeString(stdout)
		e, _ := base64.StdEncoding.DecodeString(stderr)
		return o, e
	}
	return []byte(stdout), []byte(stderr)
}
