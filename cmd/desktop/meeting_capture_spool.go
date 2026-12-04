package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"spool/internal/asr"
)

const (
	desktopMeetingRate          = 16000
	desktopMeetingChunkSamples  = 30 * desktopMeetingRate
	desktopMeetingChunkBytes    = 44 + 2*desktopMeetingChunkSamples
	desktopMeetingMaxSeq        = 4096
	desktopMeetingMaxMS         = int64(24 * 60 * 60 * 1000)
	desktopMeetingSpoolLimit    = int64(256 << 20)
	desktopMeetingMaxSpools     = 16
	desktopMeetingManifestName  = "meeting.json"
	desktopMeetingDiscardPrefix = ".discard-"
)

var errDesktopMeetingUnsafeSpoolEntry = errors.New("invalid private meeting spool entry")

// Only stable binding identifiers (not credentials or a transport URL) are
// written to disk. A recovered session cannot be attached by project alone.
type desktopMeetingManifest struct {
	Version      int    `json:"version"`
	Server       string `json:"server_key"`
	Account      string `json:"account_key"`
	Project      string `json:"project"`
	Title        string `json:"title"`
	ID           string `json:"id,omitempty"`
	AckSeq       int    `json:"ack_seq"`
	AckMS        int64  `json:"ack_ms"`
	Stopping     bool   `json:"stopping,omitempty"`
	Sealed       bool   `json:"sealed,omitempty"` // normal stop with the capture tail durably saved
	Interrupted  bool   `json:"interrupted,omitempty"`
	FinishIssued bool   `json:"finish_issued,omitempty"`
	Finished     bool   `json:"finished,omitempty"`
	Rejected     bool   `json:"rejected,omitempty"`      // 服务端明确拒收；重启后仍需显式重试
	FailedStart  bool   `json:"failed_start,omitempty"`  // 未开始采集，且本地清理失败
	MissingChunk bool   `json:"missing_chunk,omitempty"` // 已知本地分片缺失或损坏，禁止重新上传
}

type desktopMeetingChunk struct {
	seq  int
	ms   int64
	size int64
}

func (c desktopMeetingChunk) filename() string { return fmt.Sprintf("%04d.wav", c.seq) }

func desktopMeetingKey(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (m desktopMeetingManifest) matches(scope desktopMeetingScope) bool {
	return m.Server == desktopMeetingKey(scope.Server) && m.Account == desktopMeetingKey(scope.Account) &&
		(scope.Project == "" || scope.Project == m.Project)
}

func desktopMeetingOpenSpool(path string) (*os.Root, *os.File, error) {
	root, err := desktopMeetingOpenSpoolRoot(path)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*os.Root, *os.File, error) { root.Close(); return nil, nil, err }
	lock, err := desktopMeetingOpenSpoolLock(root)
	if err != nil {
		return fail(err)
	}
	if err := desktopMeetingFileLock(lock); err != nil {
		lock.Close()
		return fail(fmt.Errorf("cannot acquire meeting spool lock: %w", err))
	}
	return root, lock, nil
}

func desktopMeetingCheckSpoolFile(root *os.Root, name string) error {
	f, err := desktopMeetingOpenSpoolEntry(root, name, false)
	if err != nil {
		return err
	}
	return f.Close()
}

func desktopMeetingSyncDir(root *os.Root, name string) error {
	if runtime.GOOS == "windows" {
		return nil
	} // directory fsync is not supported on Windows
	dir, err := root.Open(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Rename is the commit point. The caller is told whether the file became
// visible even when syncing its directory failed, and never uploads on error.
func desktopMeetingAtomicWrite(root *os.Root, name string, data []byte) (bool, error) {
	temp := name + ".tmp"
	f, err := desktopMeetingCreateSpoolFile(root, temp)
	if errors.Is(err, os.ErrExist) {
		// 同一进程持有 spool 锁，写入又在 recorder.mu 下串行。
		// 残留的私有临时文件从未提交，可以清理后重试；不要接受链接或目录。
		if err = desktopMeetingCheckSpoolFile(root, temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if err = root.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		f, err = desktopMeetingCreateSpoolFile(root, temp)
	}
	if err != nil {
		return false, err
	}
	defer root.Remove(temp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	if err := root.Rename(temp, name); err != nil {
		return false, err
	}
	return true, desktopMeetingSyncDir(root, filepath.Dir(name))
}

func desktopMeetingWriteManifest(root *os.Root, dir string, m desktopMeetingManifest) (bool, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	return desktopMeetingAtomicWrite(root, filepath.Join(dir, desktopMeetingManifestName), raw)
}

func desktopMeetingReadFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := desktopMeetingOpenSpoolEntry(root, name, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, errors.New("invalid private meeting spool file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) != info.Size() {
		return nil, errors.New("meeting spool file changed while reading")
	}
	return data, err
}

func desktopMeetingWAVDuration(data []byte) (int64, error) {
	info, err := asr.ParseWAV(data)
	if err != nil {
		return 0, err
	}
	if info.DataSize > 2*desktopMeetingChunkSamples {
		return 0, errors.New("invalid meeting chunk size")
	}
	return int64(info.DurationMs), nil
}

func desktopMeetingValidKey(key string) bool {
	raw, err := hex.DecodeString(key)
	return err == nil && len(raw) == sha256.Size
}

func (r *desktopMeetingRecorder) recoverSpools() error {
	entries, err := desktopMeetingReadDir(r.root, ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".lock" {
			continue
		}
		base, discarded := strings.CutPrefix(name, desktopMeetingDiscardPrefix)
		id, err := uuid.Parse(base)
		if err != nil || id.String() != base {
			log.Printf("event=desktop_meeting_spool_recovery_failed spool=%q error=%q", name, "unexpected entry in meeting spool")
			continue
		}
		if discarded {
			if err := desktopMeetingRemoveDiscarded(r.root, name); err != nil {
				remaining, sizeErr := desktopMeetingRemainingBytes(r.root, name, r.config.spoolLimit)
				r.bytes += remaining
				log.Printf("event=desktop_meeting_spool_cleanup_failed spool=%q error=%q", name, errors.Join(err, sizeErr))
			}
			continue
		}
		if err := r.recoverSpool(name); err != nil {
			log.Printf("event=desktop_meeting_spool_recovery_failed spool=%q error=%q", name, err)
		}
	}
	return nil
}

// 已确认丢弃的目录可能是上次退出前留下的。只处理通过私有目录
// 验证的条目，不跟随被替换为链接或重解析点的路径。
func desktopMeetingRemoveDiscarded(root *os.Root, name string) error {
	dir, err := desktopMeetingOpenSpoolEntry(root, name, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := dir.Close(); err != nil {
		return err
	}
	return root.RemoveAll(name)
}

// Count files still on disk without reading audio or following links. If
// their sizes cannot be determined, conservatively reserve the whole budget.
func desktopMeetingRemainingBytes(root *os.Root, name string, limit int64) (int64, error) {
	entries, err := desktopMeetingReadDir(root, name)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return limit, err
	}
	var size int64
	for _, entry := range entries {
		if entry.IsDir() {
			return limit, errors.New("unexpected directory in meeting spool")
		}
		info, err := entry.Info()
		if err != nil {
			return limit, err
		}
		if info.Mode().IsRegular() {
			size += min(info.Size(), limit-size)
		}
	}
	return size, nil
}

func desktopMeetingReadDir(root *os.Root, name string) ([]os.DirEntry, error) {
	f, err := desktopMeetingOpenSpoolEntry(root, name, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(desktopMeetingMaxSeq + desktopMeetingMaxSpools + 8)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) >= desktopMeetingMaxSeq+desktopMeetingMaxSpools+8 {
		return nil, errors.New("too many files in meeting spool")
	}
	return entries, nil
}

func (r *desktopMeetingRecorder) recoverSpool(dir string) error {
	entries, err := desktopMeetingReadDir(r.root, dir)
	if err != nil {
		return err
	}
	raw, err := desktopMeetingReadFile(r.root, filepath.Join(dir, desktopMeetingManifestName), 8192)
	if errors.Is(err, os.ErrNotExist) {
		// A crash before publishing the initial manifest cannot have accepted PCM.
		if len(entries) == 0 {
			return r.root.Remove(dir)
		}
		if len(entries) == 1 && entries[0].Name() == desktopMeetingManifestName+".tmp" {
			temp := filepath.Join(dir, entries[0].Name())
			if err := desktopMeetingCheckSpoolFile(r.root, temp); err != nil {
				return err
			}
			if err := r.root.Remove(temp); err != nil {
				return err
			}
			return r.root.Remove(dir)
		}
	}
	if err != nil {
		return err
	}
	var m desktopMeetingManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if m.Version != 1 || !desktopMeetingValidKey(m.Server) || !desktopMeetingValidKey(m.Account) || !desktopMeetingValidProject(m.Project) || len(m.Title) > desktopMeetingMaxTitleBytes ||
		len(m.ID) > 512 || m.AckSeq < 0 || m.AckSeq > desktopMeetingMaxSeq || m.AckMS < 0 || m.AckMS > desktopMeetingMaxMS ||
		(m.AckSeq == 0) != (m.AckMS == 0) || (m.AckSeq > 0 || m.FinishIssued) && m.ID == "" ||
		(m.Interrupted || m.Sealed || m.FinishIssued || m.Rejected || m.FailedStart) && !m.Stopping || m.Sealed && m.Interrupted || m.Finished && !m.FinishIssued ||
		m.FailedStart && (m.ID != "" || m.Rejected) {
		return errors.New("invalid meeting spool metadata")
	}
	if !m.Finished {
		if len(r.sessions) >= desktopMeetingMaxSpools {
			return errors.New("too many pending meeting recordings")
		}
		for _, existing := range r.sessions {
			if existing.manifest.Server == m.Server && existing.manifest.Account == m.Account {
				return errors.New("duplicate meeting spool binding")
			}
		}
	}
	s := &desktopMeetingSession{dir: dir, manifest: m, manifestReady: true, status: "stopping"}
	var chunks [desktopMeetingMaxSeq]*desktopMeetingChunk
	var disposable []string
	var damaged bool
	for _, entry := range entries {
		name := entry.Name()
		if name == desktopMeetingManifestName {
			continue
		}
		// A temporary file was never published and was never uploaded.
		base := strings.TrimSuffix(name, ".tmp")
		if base == desktopMeetingManifestName && name != base {
			disposable = append(disposable, name)
			continue
		}
		seq, err := strconv.Atoi(strings.TrimSuffix(base, ".wav"))
		c := desktopMeetingChunk{seq: seq}
		if err != nil || seq < 1 || seq > desktopMeetingMaxSeq || base != c.filename() {
			return errors.New("unexpected meeting chunk file")
		}
		path := filepath.Join(dir, name)
		if name != base || seq <= m.AckSeq {
			disposable = append(disposable, name)
			continue
		}
		data, err := desktopMeetingReadFile(r.root, path, desktopMeetingChunkBytes)
		if err == nil {
			c.ms, err = desktopMeetingWAVDuration(data)
		}
		if err != nil {
			// Invalid paths and privacy failures still fail closed. For a
			// damaged regular file, preserve the verified-scope recording.
			if !entry.Type().IsRegular() || errors.Is(err, errDesktopMeetingUnsafeSpoolEntry) {
				return err
			}
			damaged = true
			continue
		}
		c.size = int64(len(data))
		chunks[seq-1] = &c
	}
	var recoveredBytes int64
	for _, c := range chunks[m.AckSeq:] {
		if c == nil {
			continue
		}
		if m.AckMS+s.pendingMS+c.ms > desktopMeetingMaxMS {
			return errors.New("invalid recovered meeting timeline")
		}
		if c.seq != m.AckSeq+len(s.chunks)+1 {
			s.manifest.MissingChunk = true
		}
		s.chunks = append(s.chunks, *c)
		s.pendingMS += c.ms
		recoveredBytes += c.size
	}
	// Once Finish was issued, keep its exact arguments: the previous process
	// may have died after the server accepted it but before recording the ACK.
	if m.FinishIssued && (len(s.chunks) != 0 || damaged) {
		return errors.New("invalid unfinished chunks after meeting finish")
	}
	if m.FailedStart && (len(s.chunks) != 0 || damaged) {
		return errors.New("invalid audio after failed meeting startup")
	}
	// Validate the entire recording before removing any temporary or acknowledged files.
	for _, name := range disposable {
		if err := desktopMeetingCheckSpoolFile(r.root, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	var recoveryErr error
	for _, name := range disposable {
		if err := r.root.Remove(filepath.Join(dir, name)); err != nil {
			if !damaged {
				return err
			}
			recoveryErr = err
			break
		}
	}
	if m.Finished {
		if err := r.root.Remove(filepath.Join(dir, desktopMeetingManifestName)); err != nil {
			return err
		}
		return r.root.Remove(dir)
	}
	// Create 只会在接管麦克风之后发送；重启时零分片却无服务端 ID
	// 可能是临界点取消的启动，也可能是发送 Create 后丢失确认的录音。
	// 保留可显式重试或丢弃的机会，但不自动创建一个空白会议。
	if m.FailedStart {
		r.blockStorage(s)
	} else if damaged {
		s.manifest.MissingChunk = true
		// Keep the validated duration for display, but no chunks for upload.
		s.chunks = nil
	} else if m.ID == "" && len(s.chunks) == 0 && !m.Rejected {
		s.frozen = true
		s.networkProblem = errDesktopMeetingOffline
	}
	// Legacy manifests distinguish Stop intent from an issued Finish, but do
	// not prove that a not-yet-issued normal Stop saved its tail.
	if !m.FinishIssued && !m.Interrupted && !m.Sealed {
		s.manifest.Stopping, s.manifest.Interrupted = true, true
	}
	if s.manifest != m {
		if _, err := desktopMeetingWriteManifest(r.root, dir, s.manifest); err != nil {
			if !damaged {
				return err
			}
			// Still offer discard if the quarantine flag could not be saved.
			recoveryErr = errors.Join(recoveryErr, err)
		}
	}
	if damaged {
		var sizeErr error
		s.quarantinedBytes, sizeErr = desktopMeetingRemainingBytes(r.root, dir, r.config.spoolLimit)
		recoveredBytes = s.quarantinedBytes
		recoveryErr = errors.Join(recoveryErr, sizeErr)
	}
	// Healthy saved audio can upload even if its aggregate exceeds today's
	// budget; new capture checks the budget until upload or discard frees it.
	r.bytes += recoveredBytes
	r.sessions = append(r.sessions, s)
	return recoveryErr
}
