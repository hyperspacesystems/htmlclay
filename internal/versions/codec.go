package versions

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	// maxDeltaInput is the largest version that may be stored as a delta, and the
	// largest keyframe that may serve as a dictionary. Past it a version starts its
	// own group: one bad edit in a big document costs more to encode than a keyframe.
	maxDeltaInput = 8 << 20
	// keyframeSuffix names the compressed copy of the version that started a group.
	keyframeSuffix = ".key.html.zst"
)

// stampPattern is one version name's timestamp: local wall time, its signed offset
// (or the legacy `Z`), and an optional zero-padded collision suffix. It is shared
// by the plain, keyframe and delta name shapes so all three parse the same id.
const stampPattern = `\d{4}-\d{2}-\d{2}-\d{2}-\d{2}-\d{2}-\d{3}(?:Z|[+-]\d{4})(?:-\d{2,})?`

var (
	deltaRe    = regexp.MustCompile(`^(` + stampPattern + `\.html)\.from-(` + stampPattern + `)\.zst$`)
	keyframeRe = regexp.MustCompile(`^` + stampPattern + `\.key\.html\.zst$`)
)

// keyframeName is the compressed copy of one version's whole bytes.
func keyframeName(version string) string {
	return strings.TrimSuffix(version, ".html") + keyframeSuffix
}

// deltaName names one version's delta and the keyframe it is read against, so a
// single directory listing carries the whole dependency graph.
func deltaName(version, keyframe string) string {
	return version + ".from-" + strings.TrimSuffix(keyframe, keyframeSuffix) + ".zst"
}

// windowFor is the smallest power of two at least twice the bytes the encoder has
// to match: the keyframe plus the version itself, floored at 1 MiB.
func windowFor(n int) int {
	w := 1 << 20
	for w < 2*n {
		w <<= 1
	}
	return w
}

// encodeKeyframe compresses content as a self-contained zstd frame, single segment
// so the frame header always carries the content size: the encoder drops it for a
// frame under 256 bytes unless the segment is single, and a version's reported size
// is read out of that header rather than by decoding the version.
func encodeKeyframe(content []byte) ([]byte, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
		zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true), zstd.WithSingleSegment(true))
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	return enc.EncodeAll(content, nil), nil
}

// encodeDelta compresses content against the keyframe's decoded bytes, held as a
// raw content dictionary (dictionary id 0), so the frame carries no dictionary
// with it and the keyframe is the only thing a reader needs beside it.
func encodeDelta(base, content []byte) ([]byte, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
		zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true),
		zstd.WithEncoderDictRaw(0, base), zstd.WithWindowSize(windowFor(len(base)+len(content))))
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	return enc.EncodeAll(content, nil), nil
}

// decodeFrame decodes one zstd frame, against base when it names a keyframe.
func decodeFrame(base, frame []byte) ([]byte, error) {
	opts := []zstd.DOption{zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxEntrySize)}
	if base != nil {
		opts = append(opts, zstd.WithDecoderDictRaw(0, base))
	}
	dec, err := zstd.NewReader(nil, opts...)
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	return dec.DecodeAll(frame, nil)
}

// frameContentSize reads the uncompressed size out of a stored frame's header, so
// a listing can report a version's size without decoding it.
func frameContentSize(root *os.Root, name string) (int64, bool) {
	f, err := root.Open(name)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	buf := make([]byte, zstd.HeaderMaxSize)
	n, _ := io.ReadFull(f, buf)
	var h zstd.Header
	if h.Decode(buf[:n]) != nil || !h.HasFCS {
		return 0, false
	}
	return int64(h.FrameContentSize), true
}

// keyframeBytes returns the decoded bytes of one keyframe, cached by its size and
// modification instant so a run of publishes against one group decompresses it
// once. It only reads, and only through the opened history root.
func (s *Store) keyframeBytes(ref *historyRef, name string) ([]byte, error) {
	info, err := ref.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	id := fmt.Sprintf("%s/%s/%d/%d", ref.folder, name, info.Size(), info.ModTime().UnixNano())
	if s.keyframe.id == id {
		return s.keyframe.data, nil
	}
	packed, err := readEntry(ref.root, name)
	if err != nil {
		return nil, err
	}
	data, err := decodeFrame(nil, packed)
	if err != nil {
		return nil, err
	}
	s.keyframe.id, s.keyframe.data = id, data
	return data, nil
}

// readVersion returns one version's bytes whichever way it is stored: a plain
// file, or a delta read against its keyframe. An empty delta is the keyframe's own
// bytes.
func (s *Store) readVersion(ref *historyRef, e Entry) ([]byte, error) {
	if e.plain {
		return readEntry(ref.root, e.Name)
	}
	if e.delta == "" {
		return nil, fs.ErrNotExist
	}
	base, err := s.keyframeBytes(ref, e.keyframe)
	if err != nil {
		return nil, err
	}
	frame, err := readEntry(ref.root, e.delta)
	if err != nil {
		return nil, err
	}
	if len(frame) == 0 {
		return bytes.Clone(base), nil
	}
	return decodeFrame(base, frame)
}

// storeEncoded stores content in the history's compressed format under name: a
// delta against the current group's keyframe, or a new keyframe and an empty delta
// when a new group starts. Any error leaves the caller to write a plain file.
func (s *Store) storeEncoded(ref *historyRef, entries []Entry, name string, content []byte) error {
	if frame, keyframe, ok := s.deltaInGroup(ref, entries, content); ok {
		return publishNew(ref.root, deltaName(name, keyframe), frame)
	}
	packed, err := encodeKeyframe(content)
	if err != nil {
		return err
	}
	keyframe := keyframeName(name)
	if err := publishNew(ref.root, keyframe, packed); err != nil {
		return err
	}
	return publishNew(ref.root, deltaName(name, keyframe), nil)
}

// deltaInGroup encodes content against the current group's keyframe, reporting
// false when the version must start a new group: no group, a version or keyframe
// over the delta limit, an unreadable keyframe, or a group whose deltas have
// already grown past the keyframe they are read against.
func (s *Store) deltaInGroup(ref *historyRef, entries []Entry, content []byte) ([]byte, string, bool) {
	keyframe, spent := currentGroup(entries)
	if keyframe == "" || len(content) > maxDeltaInput {
		return nil, "", false
	}
	if size, ok := frameContentSize(ref.root, keyframe); !ok || size > maxDeltaInput {
		return nil, "", false
	}
	info, err := ref.root.Lstat(keyframe)
	if err != nil {
		return nil, "", false
	}
	base, err := s.keyframeBytes(ref, keyframe)
	if err != nil {
		return nil, "", false
	}
	frame, err := encodeDelta(base, content)
	if err != nil || spent+int64(len(frame)) > info.Size() {
		return nil, "", false
	}
	return frame, keyframe, true
}

// currentGroup is the keyframe the newest stored version reads against, and how
// many delta bytes that group already carries. Only a version stored as a delta
// continues a group, so a plain version never becomes a dictionary.
func currentGroup(entries []Entry) (string, int64) {
	for i := len(entries) - 1; i >= 0; i-- {
		keyframe := entries[i].keyframe
		if keyframe == "" {
			continue
		}
		var spent int64
		for _, e := range entries {
			if e.keyframe == keyframe {
				spent += e.deltaBytes
			}
		}
		return keyframe, spent
	}
	return "", 0
}
