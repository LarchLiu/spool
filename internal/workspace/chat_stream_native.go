package workspace

import (
	"os"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

const nativeStreamProbeInterval = time.Second

// 仅探测来源文件的版本，不读取正文；状态由所属 SSE 的单个 goroutine 持有。
type nativeStreamProbe struct {
	known bool
	stamp nativeStreamStamp
}

type nativeStreamStamp struct {
	backend chatmodel.Backend
	logical string
	path    string
	info    os.FileInfo
	error   string
}

func (p *nativeStreamProbe) tracks(backend chatmodel.Backend, path string) bool {
	return p.known && p.stamp.backend == backend && p.stamp.logical == path
}

func (p *nativeStreamProbe) changed(backend chatmodel.Backend, path string) bool {
	next := nativeStreamStamp{backend: backend, logical: path}
	resolved, err := agent.ResolveSessionTranscriptPath(backend, path)
	if err == nil {
		next.path = resolved
		next.info, err = os.Stat(resolved)
		if err == nil && !next.info.Mode().IsRegular() {
			err = os.ErrNotExist
		}
	}
	if err != nil {
		next.info, next.error = nil, err.Error()
	}
	if p.known && p.stamp.same(next) {
		return false
	}
	// 记录补读前的版本，补读期间再次追加仍会在下一次探测时发现。
	p.known, p.stamp = true, next
	return true
}

func (s nativeStreamStamp) same(other nativeStreamStamp) bool {
	if s.backend != other.backend || s.logical != other.logical || s.path != other.path || s.error != other.error {
		return false
	}
	if s.info == nil || other.info == nil {
		return s.info == nil && other.info == nil
	}
	return sameHistoryFile(s.info, other.info)
}

func probeIdleNative(chat chatmodel.Session) bool {
	return chat.Status != chatmodel.StatusRunning && chat.NativeSessionPath != "" &&
		(chat.Backend == chatmodel.BackendClaude || chat.Backend == chatmodel.BackendCodex)
}
