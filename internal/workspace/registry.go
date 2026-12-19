package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
)

type AgentInfo struct {
	DisplayName    string                       `json:"display_name,omitempty"`
	Transport      string                       `json:"transport,omitempty"`
	DiscoveryState string                       `json:"discovery_state,omitempty"`
	Cleanup        string                       `json:"cleanup,omitempty"`
	Capabilities   *chatmodel.AgentCapabilities `json:"capabilities,omitempty"`
	Backend        chatmodel.Backend            `json:"backend"`
	Summary        *chatmodel.EntitySummary     `json:"summary,omitempty"`
	Enabled        bool                         `json:"enabled"`
	Executable     string                       `json:"-"`
	ResolvedPath   string                       `json:"-"`
	Installed      bool                         `json:"installed"`
	Version        string                       `json:"version"`
	ConfigRevision string                       `json:"config_revision,omitempty"`
	Catalog        chatmodel.CodexCatalog       `json:"catalog"`
	CheckedAt      int64                        `json:"checked_at"`
	LastSuccessAt  int64                        `json:"last_success_at"`
	Error          string                       `json:"error,omitempty"`
}

// agentRecord keeps private executable paths in SQLite without exposing them over the chat API.
type agentRecord struct {
	AgentInfo
	Executable   string `json:"executable"`
	ResolvedPath string `json:"resolved_path"`
}

var localAgentBackends = [...]chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude}

func (s *Store) Agents() ([]AgentInfo, error) {
	out := []AgentInfo{}
	summaries, err := s.entitySummaries("agent")
	if err != nil {
		return nil, err
	}
	models, err := s.entitySummaries("model")
	if err != nil {
		return nil, err
	}
	for _, backend := range []chatmodel.Backend{chatmodel.BackendCodex, chatmodel.BackendClaude, chatmodel.BackendDSH, chatmodel.BackendAntigravity} {
		var body string
		err := s.db.QueryRow(`SELECT body FROM agents WHERE backend=?`, backend).Scan(&body)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		var v agentRecord
		if err == sql.ErrNoRows {
			v.AgentInfo = AgentInfo{Backend: backend, Enabled: true, Catalog: chatmodel.CodexCatalog{Models: []chatmodel.CodexModel{}}}
		} else {
			if err = json.Unmarshal([]byte(body), &v); err != nil {
				return nil, err
			}
		}
		if backend == chatmodel.BackendDSH {
			v.Enabled = err != sql.ErrNoRows && v.Enabled
			v.DisplayName, v.Transport = backend.Label(), "dsh-native"
			if v.Capabilities == nil {
				v.Capabilities = &chatmodel.AgentCapabilities{}
			}
			if v.DiscoveryState == "" {
				v.DiscoveryState = "not_discovered"
			}
			if v.DiscoveryState == "ready" || v.Capabilities.Commands || v.Capabilities.NativeSkills || v.Capabilities.Config || v.Capabilities.MCP || v.Capabilities.LibraryMCP || v.Capabilities.LibrarySkills {
				capabilities := dshSessionCapabilitiesFor(s.dshMCPBridgeEnabled())
				v.Capabilities = &capabilities
			}
		}
		if backend.IsACP() {
			v.Enabled = err != sql.ErrNoRows && v.Enabled
			v.DisplayName, v.Transport = backend.Label(), "acp-stdio"
			v.Cleanup = "owned-process"
			if runtime.GOOS == "darwin" {
				v.Cleanup = "process-group-limited"
			}
			if v.Capabilities == nil {
				v.Capabilities = &chatmodel.AgentCapabilities{}
			}
			if backend == chatmodel.BackendAntigravity {
				v.Capabilities.HistoryBind = true
				v.Capabilities.ConfigCatalog = true
			}
			if v.DiscoveryState == "" {
				v.DiscoveryState = "not_discovered"
			}
		}
		if backend.Native() {
			if v.Capabilities == nil {
				v.Capabilities = &chatmodel.AgentCapabilities{}
			}
			v.Capabilities.LibraryMCP, v.Capabilities.LibraryStdio, v.Capabilities.LibrarySkills = true, true, true
			v.Capabilities.LibrarySSE = backend == chatmodel.BackendClaude
		}
		v.AgentInfo.Executable = v.Executable
		v.AgentInfo.ResolvedPath = v.ResolvedPath
		v.ConfigRevision = acpPublicConfigRevision(v.AgentInfo)
		v.Summary = summaries[string(backend)]
		for i := range v.Catalog.Models {
			v.Catalog.Models[i].Summary = models[string(backend)+":"+v.Catalog.Models[i].Model]
		}
		out = append(out, v.AgentInfo)
	}
	return out, nil
}
func (s *Store) saveAgent(v AgentInfo) error {
	// A discovery refresh owns capabilities, never the maintained descriptions.
	v.Summary = nil
	v.Catalog = v.Catalog.Clone()
	for i := range v.Catalog.Models {
		v.Catalog.Models[i].Summary = nil
	}
	b, err := json.Marshal(agentRecord{v, v.Executable, v.ResolvedPath})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO agents VALUES(?,?) ON CONFLICT(backend) DO UPDATE SET body=excluded.body WHERE body<>excluded.body`, v.Backend, string(b))
	return s.notify(err, changeAgents)
}
func (s *Store) ConfigureAgent(backend chatmodel.Backend, enabled bool, path string) error {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	if !backend.Valid() {
		return fmt.Errorf("invalid agent")
	}
	all, err := s.Agents()
	if err != nil {
		return err
	}
	for _, v := range all {
		if v.Backend == backend {
			if v.Executable != strings.TrimSpace(path) {
				v.Installed = false
				v.Error = "Executable changed; waiting for discovery"
			}
			v.Enabled = enabled
			v.Executable = strings.TrimSpace(path)
			return s.saveAgent(v)
		}
	}
	return fmt.Errorf("agent is not registered")
}

type Registry struct {
	store *Store
	mu    sync.Mutex
}

func NewRegistry(s *Store) *Registry { return &Registry{store: s} }
func (r *Registry) Refresh(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.store.Agents()
	if err != nil {
		return err
	}
	runner := agent.NewCLIRunner()
	defer runner.Close()
	runner.ConfigureBinaries(agentBinaries(all))
	for _, v := range all {
		if err = ctx.Err(); err != nil {
			return err
		}
		if v.Backend == chatmodel.BackendDSH {
			if err = r.refreshDSH(ctx, v); err != nil {
				return err
			}
			continue
		}
		if v.Backend.IsACP() {
			if err = r.refreshACP(ctx, v); err != nil {
				return err
			}
			continue
		}
		previousError := v.Error
		v.CheckedAt = time.Now().UnixMilli()
		v.Error = ""
		path, e := runner.Binary(v.Backend)
		v.Installed = e == nil
		v.ResolvedPath = path
		if e == nil {
			version, probeErr := agent.Version(ctx, path)
			e = probeErr
			if e == nil {
				v.Version = version
			}
			if e == nil && v.Enabled {
				var catalog chatmodel.CodexCatalog
				if v.Backend == chatmodel.BackendCodex {
					catalog, e = runner.CodexModels(ctx)
				} else {
					catalog, e = agent.DiscoverClaudeModels(ctx, path)
				}
				if e == nil {
					v.Catalog = catalog
					v.LastSuccessAt = time.Now().UnixMilli()
				}
			}
		}
		if e != nil {
			v.Error = chatmodel.Clip(e.Error(), 1024)
			if v.Error != previousError && ctx.Err() == nil {
				log.Printf("event=agent_discovery_failed backend=%s error=%q", v.Backend, v.Error)
			}
		}
		// A slow probe must never overwrite a path or enabled flag edited in
		// the desktop while discovery was in progress.
		r.store.agentMu.Lock()
		latest, readErr := r.store.Agents()
		if readErr == nil {
			for _, current := range latest {
				if current.Backend == v.Backend && current.Executable == v.Executable && current.Enabled == v.Enabled {
					readErr = r.store.saveAgent(v)
				}
			}
		}
		r.store.agentMu.Unlock()
		if err = readErr; err != nil {
			return err
		}
	}
	return nil
}
func (r *Registry) Run(ctx context.Context) {
	refresh := func() {
		if err := r.Refresh(ctx); err != nil && ctx.Err() == nil {
			log.Printf("event=agent_registry_failed error=%q", err)
		}
	}
	refresh()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}

func agentBinaries(agents []AgentInfo) map[chatmodel.Backend]string {
	binaries := make(map[chatmodel.Backend]string, len(agents))
	for _, info := range agents {
		binaries[info.Backend] = info.Executable
	}
	return binaries
}
