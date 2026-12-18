package bridge

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOutputBufferUTF8Pagination(t *testing.T) {
	b := newOutputBuffer(10000)
	b.append('o', []byte("你好"))
	b.append('e', []byte("世界"))
	b.append('o', []byte("abc"))
	if b.endOffset != 15 {
		t.Fatalf("endOffset=%d want 15", b.endOffset)
	}
	var outStdout, outStderr bytes.Buffer
	offset := int64(0)
	pages := 0
	for {
		p := b.read(offset, 5)
		if !utf8.Valid(p.Stdout) || !utf8.Valid(p.Stderr) {
			t.Fatalf("page at %d is not valid UTF-8: stdout=%q stderr=%q", offset, p.Stdout, p.Stderr)
		}
		outStdout.Write(p.Stdout)
		outStderr.Write(p.Stderr)
		pages++
		if p.Gap {
			t.Fatalf("unexpected gap at %d", offset)
		}
		if p.NextOffset <= offset && p.NextOffset < b.endOffset {
			t.Fatalf("no forward progress: offset=%d next=%d", offset, p.NextOffset)
		}
		offset = p.NextOffset
		if !p.HasMore {
			break
		}
		if pages > 20 {
			t.Fatal("too many pages")
		}
	}
	if outStdout.String() != "你好abc" {
		t.Fatalf("stdout=%q want 你好abc", outStdout.String())
	}
	if outStderr.String() != "世界" {
		t.Fatalf("stderr=%q want 世界", outStderr.String())
	}
	if pages < 2 {
		t.Fatalf("expected multiple pages, got %d", pages)
	}
	if offset != 15 {
		t.Fatalf("final offset=%d want 15", offset)
	}
}

func TestOutputBufferTruncationAndGap(t *testing.T) {
	b := newOutputBuffer(100)
	b.append('o', bytes.Repeat([]byte("a"), 150))
	if b.startOffset() != 50 || b.endOffset != 150 {
		t.Fatalf("start=%d end=%d", b.startOffset(), b.endOffset)
	}
	if !b.truncated() {
		t.Fatal("buffer must report truncation")
	}
	// Reading an evicted offset reports the gap and available_from.
	p := b.read(0, 32)
	if !p.Gap || !p.Truncated || p.AvailableFrom != 50 || p.NextOffset != 50 || p.HasMore != true {
		t.Fatalf("gap page: %+v", p)
	}
	if len(p.Stdout) != 0 || len(p.Stderr) != 0 {
		t.Fatal("gap page must not silently return data")
	}
	// Read from available_from and reassemble the remaining 100 bytes.
	var got bytes.Buffer
	off := int64(50)
	for {
		pg := b.read(off, 32)
		got.Write(pg.Stdout)
		off = pg.NextOffset
		if !pg.HasMore {
			break
		}
	}
	if got.Len() != 100 || off != 150 {
		t.Fatalf("tail len=%d off=%d", got.Len(), off)
	}
	// Offset beyond end clamps to end.
	p = b.read(999, 32)
	if len(p.Stdout) != 0 || p.Truncated != true {
		t.Fatalf("beyond-end page: %+v", p)
	}
}

func TestOutputBufferEvict(t *testing.T) {
	b := newOutputBuffer(100)
	b.append('o', []byte("hello"))
	dropped := b.dropAll()
	if dropped != 5 {
		t.Fatalf("dropped=%d", dropped)
	}
	if b.startOffset() != 5 || b.endOffset != 5 || !b.evicted {
		t.Fatalf("after evict: start=%d end=%d evicted=%v", b.startOffset(), b.endOffset, b.evicted)
	}
	p := b.read(0, 32)
	if !p.Gap || p.AvailableFrom != 5 || p.NextOffset != 5 || p.HasMore {
		t.Fatalf("evicted gap page: %+v", p)
	}
	p = b.read(5, 32)
	if len(p.Stdout) != 0 || !p.Truncated {
		t.Fatalf("evicted end page: %+v", p)
	}
}

func TestOutputBufferLargeSingleAppend(t *testing.T) {
	b := newOutputBuffer(10)
	b.append('o', []byte("0123456789abcdef"))
	if b.startOffset() != 6 || b.endOffset != 16 {
		t.Fatalf("start=%d end=%d", b.startOffset(), b.endOffset)
	}
	p := b.read(6, 32)
	if string(p.Stdout) != "6789abcdef" {
		t.Fatalf("stdout=%q", p.Stdout)
	}
}

func TestEncodeOutputBase64Fallback(t *testing.T) {
	raw := []byte{0xff, 0xfe, 0x00, 'a'}
	s, e, enc := EncodeOutput(raw, nil)
	if enc != "base64" {
		t.Fatalf("encoding=%q", enc)
	}
	o, er := DecodeOutput(s, e, enc)
	if !bytes.Equal(o, raw) || len(er) != 0 {
		t.Fatalf("roundtrip mismatch: %v %v", o, er)
	}
	s, e, enc = EncodeOutput([]byte("ok"), []byte("err"))
	if enc != "" || strings.TrimSpace(s+e) == "" {
		t.Fatalf("utf8 encode: %q %q %q", s, e, enc)
	}
}
