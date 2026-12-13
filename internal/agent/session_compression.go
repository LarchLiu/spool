package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"

	chatmodel "spool/internal/model"
)

// LogicalSessionTranscriptPath identifies a rollout independently of its storage format.
func LogicalSessionTranscriptPath(backend chatmodel.Backend, path string) string {
	if CompressedSessionTranscript(backend, path) {
		return strings.TrimSuffix(path, ".zst")
	}
	return path
}

// ResolveSessionTranscriptPath follows Codex's logical JSONL path across cold
// compression and materialization. Prefer the plain file when both exist.
func ResolveSessionTranscriptPath(backend chatmodel.Backend, path string) (string, error) {
	if !backend.Native() {
		return "", errNativeSessionAddress
	}
	if path == "" {
		return "", os.ErrNotExist
	}
	if backend != chatmodel.BackendCodex {
		_, err := os.Stat(path)
		return path, err
	}
	plain := LogicalSessionTranscriptPath(backend, path)
	if info, err := os.Stat(plain); err == nil && info.Mode().IsRegular() {
		return plain, nil
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	compressed := plain + ".zst"
	if info, err := os.Stat(compressed); err != nil {
		return "", err
	} else if !info.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return compressed, nil
}

func CompressedSessionTranscript(backend chatmodel.Backend, path string) bool {
	return backend == chatmodel.BackendCodex && strings.HasSuffix(path, ".jsonl.zst")
}

// SessionTranscript holds the exact file selected by the caller. In particular,
// a plain sibling appearing later cannot change what this handle reads.
// The handle is used by one reader at a time.
type SessionTranscript struct {
	file       *os.File
	info       os.FileInfo
	backend    chatmodel.Backend
	compressed bool
}

func OpenSessionTranscript(backend chatmodel.Backend, path string) (*SessionTranscript, error) {
	if !backend.Native() {
		return nil, errNativeSessionAddress
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		return nil, os.ErrNotExist
	}
	return &SessionTranscript{file: file, info: opened, backend: backend, compressed: CompressedSessionTranscript(backend, path)}, nil
}

func openResolvedTranscript(backend chatmodel.Backend, path string) (*SessionTranscript, error) {
	resolved, err := ResolveSessionTranscriptPath(backend, path)
	if err != nil {
		return nil, err
	}
	return OpenSessionTranscript(backend, resolved)
}

func (t *SessionTranscript) Path() string      { return t.file.Name() }
func (t *SessionTranscript) Info() os.FileInfo { return t.info }
func (t *SessionTranscript) Close() error      { return t.file.Close() }

// WithDecodedRecords streams exactly the initially opened source.
func (t *SessionTranscript) WithDecodedRecords(ctx context.Context, use func(io.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var input io.Reader = io.NewSectionReader(t.file, 0, t.info.Size())
	if t.compressed {
		decoder, err := zstd.NewReader(transcriptContextReader{ctx, input}, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		if err != nil {
			return err
		}
		defer decoder.Close()
		input = decoder
	}
	err := use(transcriptContextReader{ctx, input})
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// visitDecodedRecords skips oversize records without retaining their bodies.
// The reusable slice belongs to this scan and cannot escape visit.
func visitDecodedRecords(input io.Reader, maxBytes int, visit func([]byte, int64, bool) bool) error {
	reader := bufio.NewReaderSize(input, 64<<10)
	var line []byte
	var start, position int64
	tooLarge := false
	for {
		fragment, err := reader.ReadSlice('\n')
		position += int64(len(fragment))
		tooLarge = tooLarge || len(line)+len(fragment) > maxBytes
		if !tooLarge {
			line = append(line, fragment...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return err
		}
		if !tooLarge && len(line) > 0 && visit(line, start, err != io.EOF) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		line, start, tooLarge = line[:0], position, false
	}
}

const transcriptAnchorBytes = 256

// Boundary returns the decoded length and an anchor over its first and last bytes.
// A resumed plain rollout can verify the same anchor without decompressing again.
func (t *SessionTranscript) Boundary(ctx context.Context) (int64, string, error) {
	if !t.compressed {
		anchor, err := t.BoundaryAnchor(ctx, t.info.Size())
		return t.info.Size(), anchor, err
	}
	var size int64
	var head, tail []byte
	err := t.WithDecodedRecords(ctx, func(input io.Reader) error {
		buf := make([]byte, 64<<10)
		for {
			n, err := input.Read(buf)
			size += int64(n)
			head = append(head, buf[:min(n, transcriptAnchorBytes-len(head))]...)
			if n >= transcriptAnchorBytes {
				tail = append(tail[:0], buf[n-transcriptAnchorBytes:n]...)
			} else if n > 0 {
				keep := min(len(tail), transcriptAnchorBytes-n)
				copy(tail, tail[len(tail)-keep:])
				tail = append(tail[:keep], buf[:n]...)
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		return -1, "", err
	}
	return size, boundaryFingerprint(head, tail), nil
}

func (t *SessionTranscript) BoundaryAnchor(ctx context.Context, offset int64) (string, error) {
	if offset < 0 {
		return "", io.ErrUnexpectedEOF
	}
	if t.compressed {
		// The saved boundary may precede records appended after the resume.
		var anchor string
		err := t.WithDecodedRecords(ctx, func(input io.Reader) error {
			size := min(offset, transcriptAnchorBytes)
			head, tail := make([]byte, size), make([]byte, size)
			if _, err := io.ReadFull(input, head); err != nil {
				return err
			}
			if offset < 2*size {
				copy(tail, head[offset-size:])
				_, err := io.ReadFull(input, tail[2*size-offset:])
				anchor = boundaryFingerprint(head, tail)
				return err
			}
			if _, err := io.CopyN(io.Discard, input, offset-2*size); err != nil {
				return err
			}
			_, err := io.ReadFull(input, tail)
			anchor = boundaryFingerprint(head, tail)
			return err
		})
		return anchor, err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if offset > t.info.Size() {
		return "", io.ErrUnexpectedEOF
	}
	size := min(offset, transcriptAnchorBytes)
	head, tail := make([]byte, size), make([]byte, size)
	if _, err := t.file.ReadAt(head, 0); err != nil {
		return "", err
	}
	if _, err := t.file.ReadAt(tail, offset-size); err != nil {
		return "", err
	}
	return boundaryFingerprint(head, tail), nil
}

func boundaryFingerprint(head, tail []byte) string {
	digest := sha256.New()
	_, _ = digest.Write(head)
	_, _ = digest.Write(tail)
	return hex.EncodeToString(digest.Sum(nil))
}

type transcriptContextReader struct {
	ctx context.Context
	io.Reader
}

func (r transcriptContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

type transcriptContextReaderAt struct {
	ctx context.Context
	io.ReaderAt
}

func (r transcriptContextReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.ReaderAt.ReadAt(p, offset)
}

// Bound disk use across concurrent readers as well as per snapshot. Prefix and
// sequential readers never acquire a slot or write any temporary data.
const maxDecodedTranscriptSnapshot = 256 << 20

var transcriptSnapshotSlots = make(chan struct{}, 2)
var errTranscriptSnapshotTooLarge = errors.New("decoded transcript exceeds the history snapshot limit")

// WithRandomAccess shares a decoded snapshot across the index and its turn reads.
// The callback must not retain the reader.
func (t *SessionTranscript) WithRandomAccess(ctx context.Context, use func(io.ReaderAt, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !t.compressed {
		return use(transcriptContextReaderAt{ctx, t.file}, t.info.Size())
	}
	select {
	case transcriptSnapshotSlots <- struct{}{}:
		defer func() { <-transcriptSnapshotSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return t.withDecodedSnapshot(ctx, maxDecodedTranscriptSnapshot, use)
}

func (t *SessionTranscript) withDecodedSnapshot(ctx context.Context, limit int64, use func(io.ReaderAt, int64) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	base := os.TempDir()
	if run := os.Getenv("SPOOL_RUN_ROOT"); run == "" || filepath.Clean(base) != filepath.Join(run, "tmp") {
		base = filepath.Join(base, "spool-"+strconv.Itoa(os.Getuid()), "spool")
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(base, "transcript.*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file, err := os.OpenFile(filepath.Join(dir, "history.jsonl"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	var size int64
	err = t.WithDecodedRecords(ctx, func(input io.Reader) error {
		var err error
		size, err = io.Copy(file, io.LimitReader(input, limit))
		if err == nil && size == limit {
			var next [1]byte
			if n, readErr := io.ReadFull(input, next[:]); n > 0 {
				return errTranscriptSnapshotTooLarge
			} else if readErr != io.EOF {
				return readErr
			}
		}
		return err
	})
	if err != nil {
		return err
	}
	return use(transcriptContextReaderAt{ctx, file}, size)
}
