package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"

	"spool/internal/asr"
)

const (
	meetingAcousticMarginMs = 15_000
	meetingAcousticCoreMs   = asr.DialogueAcousticWindowMs - 2*meetingAcousticMarginMs
	meetingSpeakerSampleMs  = 12_000

	// Bump when acoustic windows, sampling, vector interpretation, or stitching change.
	meetingAcousticAlgorithm = "long-dialogue/v1"
)

type dialogueSplitter func(context.Context, string, int, int) ([]asr.SpeakerTurn, error)
type dialogueEmbedder func(context.Context, []string) ([][]float32, error)

type meetingAcousticSpeaker struct {
	Turns  []asr.SpeakerTurn `json:"turns"`
	Vector []float32         `json:"vector,omitempty"`
}

type meetingAcousticWindow struct {
	core, audio meetingDiarizationSpan
}

func meetingAcousticWindows(duration int) []meetingAcousticWindow {
	var windows []meetingAcousticWindow
	for start := 0; start < duration; start += meetingAcousticCoreMs {
		end := min(duration, start+meetingAcousticCoreMs)
		windows = append(windows, meetingAcousticWindow{
			core:  meetingDiarizationSpan{start, end},
			audio: meetingDiarizationSpan{max(0, start-meetingAcousticMarginMs), min(duration, end+meetingAcousticMarginMs)},
		})
	}
	return windows
}

func (s *Store) buildMeetingLongClusters(ctx context.Context, job meetingDialogueJob, dir string, inference meetingDialogueInference) ([][]meetingDiarizationSpan, error) {
	if inference.embed == nil || inference.acousticFingerprint == nil {
		return nil, asr.ErrUnavailable
	}
	resources, err := inference.acousticFingerprint(ctx)
	if err != nil {
		return nil, err
	}
	if resources == "" {
		return nil, asr.ErrUnavailable
	}
	fingerprint := fmt.Sprintf("%s/%d/%d/%s", meetingAcousticAlgorithm, job.durationMs, job.speakers, resources)
	if err := s.discardIncompatibleAcousticWindows(ctx, job, fingerprint); err != nil {
		return nil, err
	}
	checkResources := func() error {
		current, err := inference.acousticFingerprint(ctx)
		if err != nil {
			return err
		}
		if current != resources {
			return asr.ErrUnavailable
		}
		return nil
	}
	windows := meetingAcousticWindows(job.durationMs)
	parts := make([][]meetingAcousticSpeaker, len(windows))
	for i, window := range windows {
		var payload string
		err := s.db.QueryRowContext(ctx, `SELECT payload FROM project_meeting_dialogue_acoustics WHERE meeting_id=? AND window_idx=? AND fingerprint=?`,
			job.id, i, fingerprint).Scan(&payload)
		switch {
		case err == nil:
			if err := json.Unmarshal([]byte(payload), &parts[i]); err != nil {
				return nil, err
			}
		case errors.Is(err, sql.ErrNoRows):
			if err := checkResources(); err != nil {
				return nil, err
			}
			part, err := s.buildMeetingAcousticWindow(ctx, job, dir, window, inference.split, inference.embed)
			if err != nil {
				return nil, err
			}
			// A runtime or model can be replaced between the split and embed calls.
			if err := checkResources(); err != nil {
				return nil, err
			}
			if err := s.saveMeetingAcousticWindow(ctx, job, i, fingerprint, part); err != nil {
				return nil, err
			}
			parts[i] = part
		default:
			return nil, err
		}
	}
	turns, err := stitchMeetingAcoustics(ctx, windows, parts, job.speakers)
	if err != nil {
		return nil, err
	}
	return meetingDiarizationClusters(turns, []meetingDiarizationSpan{{0, job.durationMs}}), nil
}

func clearMeetingAcousticProgress(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM project_meeting_dialogue_acoustics WHERE meeting_id=?`, id)
	return err
}

func (s *Store) discardIncompatibleAcousticWindows(ctx context.Context, job meetingDialogueJob, fingerprint string) error {
	var incompatible bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_meeting_dialogue_acoustics WHERE meeting_id=? AND fingerprint<>?)`,
		job.id, fingerprint).Scan(&incompatible); err != nil || !incompatible {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := markMeetingDialogueProgress(ctx, tx, job); err != nil {
		return err
	}
	if err := clearMeetingAcousticProgress(ctx, tx, job.id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) saveMeetingAcousticWindow(ctx context.Context, job meetingDialogueJob, idx int, fingerprint string, part []meetingAcousticSpeaker) error {
	data, err := json.Marshal(part)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := markMeetingDialogueProgress(ctx, tx, job); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO project_meeting_dialogue_acoustics(meeting_id,window_idx,fingerprint,payload) VALUES(?,?,?,?)`, job.id, idx, fingerprint, string(data)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) buildMeetingAcousticWindow(ctx context.Context, job meetingDialogueJob, dir string, window meetingAcousticWindow, split dialogueSplitter, embed dialogueEmbedder) ([]meetingAcousticSpeaker, error) {
	wav, err := os.CreateTemp(dir, "acoustics-*.wav")
	if err != nil {
		return nil, err
	}
	defer os.Remove(wav.Name())
	defer wav.Close()
	coverage, err := s.writeMeetingAudioRange(ctx, job.id, window.audio, wav)
	if err != nil {
		return nil, err
	}
	// 自动估计局部人数。强制每个窗口出现全场人数会把单人长发言拆成多个簇。
	turns, err := split(ctx, wav.Name(), window.audio.end-window.audio.start, 0)
	if err != nil {
		return nil, err
	}
	clusters := meetingDiarizationClusters(turns, coverage)
	if len(clusters) > 2*asr.DialogueMaxSpeakers {
		return nil, errors.New("too many local speaker clusters")
	}
	part := make([]meetingAcousticSpeaker, len(clusters))
	var paths []string
	var indices []int
	for i, spans := range clusters {
		var core bool
		for _, v := range spans {
			turn := asr.SpeakerTurn{StartMs: v.start + window.audio.start, EndMs: v.end + window.audio.start}
			part[i].Turns = append(part[i].Turns, turn)
			core = core || min(turn.EndMs, window.core.end) > max(turn.StartMs, window.core.start)
		}
		if !core || job.speakers == 1 {
			continue
		}
		clean := exclusiveMeetingSpeakerSpans(clusters, i)
		file := filepath.Join(dir, fmt.Sprintf("speaker-%d.wav", i))
		ready, err := writeMeetingSpeakerSample(wav, file, clean)
		if err != nil {
			return nil, err
		}
		if ready {
			defer os.Remove(file)
			paths = append(paths, file)
			indices = append(indices, i)
		}
	}
	for first := 0; first < len(paths); first += asr.SpeakerEmbeddingMaxBatch {
		last := min(len(paths), first+asr.SpeakerEmbeddingMaxBatch)
		vectors, err := embed(ctx, paths[first:last])
		if err != nil {
			return nil, err
		}
		if len(vectors) != last-first {
			return nil, errors.New("incomplete speaker embeddings")
		}
		for i, v := range vectors {
			part[indices[first+i]].Vector = v
		}
	}
	return part, nil
}

func exclusiveMeetingSpeakerSpans(clusters [][]meetingDiarizationSpan, speaker int) []meetingDiarizationSpan {
	var other []meetingDiarizationSpan
	for i, spans := range clusters {
		if i != speaker {
			other = append(other, spans...)
		}
	}
	sort.Slice(other, func(i, j int) bool { return other[i].start < other[j].start })
	var blocked []meetingDiarizationSpan
	for _, v := range other {
		blocked = appendMeetingDiarizationSpan(blocked, v)
	}
	var clean []meetingDiarizationSpan
	j := 0
	for _, v := range clusters[speaker] {
		for j < len(blocked) && blocked[j].end <= v.start {
			j++
		}
		start := v.start
		for k := j; k < len(blocked) && blocked[k].start < v.end; k++ {
			clean = appendMeetingDiarizationSpan(clean, meetingDiarizationSpan{start, blocked[k].start})
			start = max(start, blocked[k].end)
		}
		clean = appendMeetingDiarizationSpan(clean, meetingDiarizationSpan{start, v.end})
	}
	return clean
}

func writeMeetingSpeakerSample(wav *os.File, name string, clean []meetingDiarizationSpan) (bool, error) {
	// 选用较长的独占发言，避开边界附近和频繁抢话的片段。
	sort.SliceStable(clean, func(i, j int) bool { return clean[i].end-clean[i].start > clean[j].end-clean[j].start })
	var sample []byte
	for _, v := range clean {
		duration := min(v.end-v.start-120, 4000, meetingSpeakerSampleMs-len(sample)/meetingDiarizationPCMBytesMs)
		if duration < 500 {
			break
		}
		offset := v.start + (v.end-v.start-duration)/2
		first := len(sample)
		sample = append(sample, make([]byte, duration*meetingDiarizationPCMBytesMs)...)
		if _, err := wav.ReadAt(sample[first:], int64(44+offset*meetingDiarizationPCMBytesMs)); err != nil {
			return false, err
		}
	}
	if len(sample) < asr.SpeakerEmbeddingMinDurationMs*meetingDiarizationPCMBytesMs {
		return false, nil
	}
	header := asr.EncodePCM16WAV(nil, asr.RequiredSampleRate)
	setMeetingWAVSize(header, len(sample))
	return true, os.WriteFile(name, append(header, sample...), 0o600)
}

type acousticCluster struct {
	window    int
	coreMs    int
	spans     []meetingDiarizationSpan
	exclusive []meetingDiarizationSpan
	vector    []float32
}

type acousticLink struct {
	score    float64
	count    int
	distinct bool // positive evidence that the groups represent different speakers
}

const (
	meetingAcousticMergeScore    = 0.45
	meetingAcousticConflictScore = 0.20
)

func stitchMeetingAcoustics(ctx context.Context, windows []meetingAcousticWindow, parts [][]meetingAcousticSpeaker, speakers int) ([]asr.SpeakerTurn, error) {
	var local []acousticCluster
	for i, part := range parts {
		spans := make([][]meetingDiarizationSpan, len(part))
		for j, v := range part {
			for _, turn := range v.Turns {
				spans[j] = append(spans[j], meetingDiarizationSpan{turn.StartMs, turn.EndMs})
			}
		}
		for j, v := range part {
			milliseconds := speakerSpansIn(spans[j], windows[i].core)
			if milliseconds > 0 {
				local = append(local, acousticCluster{
					window: i, coreMs: milliseconds, spans: spans[j],
					exclusive: exclusiveMeetingSpeakerSpans(spans, j), vector: v.Vector,
				})
			}
		}
	}
	if len(local) == 0 {
		return nil, errors.New("no speaker turns in recording")
	}
	groups, err := clusterMeetingAcoustics(ctx, windows, local, speakers)
	if err != nil {
		return nil, err
	}
	var result []asr.SpeakerTurn
	for label, group := range groups {
		for _, id := range group {
			v := local[id]
			for _, span := range v.spans {
				start := max(span.start, windows[v.window].core.start)
				end := min(span.end, windows[v.window].core.end)
				if end > start {
					result = append(result, asr.SpeakerTurn{StartMs: start, EndMs: end, Cluster: label})
				}
			}
		}
	}
	return result, nil
}

func clusterMeetingAcoustics(ctx context.Context, windows []meetingAcousticWindow, local []acousticCluster, speakers int) ([][]int, error) {
	if speakers == 1 {
		group := make([]int, len(local))
		for i := range group {
			group[i] = i
		}
		return [][]int{group}, nil
	}
	n := len(local)
	groups := make([][]int, n)
	links := make([]acousticLink, n*n)
	confidence := make([]float64, n)
	for i, a := range local {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		groups[i] = []int{i}
		for j := 0; j < i; j++ {
			link := meetingAcousticLink(windows, a, local[j])
			links[i*n+j], links[j*n+i] = link, link
		}
	}
	// 平均连接聚类在整场统一完成，保证后半段可与开头的发言归为同一人。
	// 局部同时发言的两个簇不合并。缺少匹配证据且超过人数的零散簇留给未知标签或校对。
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		best, left, right := meetingAcousticMergeScore, -1, -1
		for i, a := range groups {
			if len(a) == 0 {
				continue
			}
			for j := 0; j < i; j++ {
				link := links[i*n+j]
				if len(groups[j]) == 0 || link.distinct || link.count == 0 {
					continue
				}
				if score := link.score / float64(link.count); score > best {
					best, left, right = score, j, i
				}
			}
		}
		if left == -1 {
			break
		}
		groups[left] = append(groups[left], groups[right]...)
		groups[right] = nil
		confidence[left] += confidence[right] + best
		for i, g := range groups {
			if i == left || len(g) == 0 {
				continue
			}
			a, b := links[left*n+i], links[right*n+i]
			v := acousticLink{score: a.score + b.score, count: a.count + b.count, distinct: a.distinct || b.distinct}
			links[left*n+i], links[i*n+left] = v, v
		}
	}
	duration := make([]int, n)
	supported := make([]bool, n)
	for g, members := range groups {
		for _, id := range members {
			duration[g] += local[id].coreMs
		}
		supported[g] = confidence[g] > 0
		if len(members) > 0 && !supported[g] {
			for other, peers := range groups {
				if len(peers) > 0 && links[g*n+other].distinct {
					supported[g] = true
					break
				}
			}
		}
	}
	var kept []int
	for len(kept) < speakers {
		best, bestTier, bestSupport := -1, -1, -1.0
		for g, ms := range duration {
			if ms == 0 {
				continue
			}
			independent, possibleAlias := true, false
			for _, other := range kept {
				link := links[g*n+other]
				independent = independent && link.distinct
				possibleAlias = possibleAlias || (!link.distinct && link.count != 0)
			}
			tier := 0
			switch {
			case len(kept) == 0:
				// Anchor on a confidently linked group if one exists, otherwise
				// prefer an isolated group with independent evidence over duration alone.
				if confidence[g] > 0 {
					tier = 2
				} else if supported[g] {
					tier = 1
				}
			case independent:
				tier = 2
			case confidence[g] > 0 && !possibleAlias:
				tier = 1
			default:
				// No evidence that another speaker label is warranted.
				continue
			}
			// Compare duration and the strength of repeated matches within each tier.
			support := math.Log1p(float64(ms)/1000) + math.Log1p(confidence[g])
			if tier > bestTier || tier == bestTier && support > bestSupport {
				best, bestTier, bestSupport = g, tier, support
			}
		}
		if best == -1 {
			break
		}
		kept = append(kept, best)
		duration[best] = 0
	}
	result := make([][]int, 0, len(kept))
	for _, g := range kept {
		result = append(result, groups[g])
	}
	return result, nil
}

func meetingAcousticLink(windows []meetingAcousticWindow, a, b acousticCluster) acousticLink {
	if a.window == b.window && speakerSpanOverlap(a.spans, b.spans) >= 250 {
		return acousticLink{distinct: true}
	}
	var link acousticLink
	if len(a.vector) > 0 && len(a.vector) == len(b.vector) {
		var score float64
		for i, v := range a.vector {
			score += float64(v) * float64(b.vector[i])
		}
		if !math.IsNaN(score) && !math.IsInf(score, 0) {
			// Adjacent windows sometimes disagree about which voice is exclusive
			// at the same time. Don't override conflicting vectors or let a
			// missing-vector cluster bridge the conflict transitively.
			if score <= meetingAcousticConflictScore {
				return acousticLink{distinct: true}
			}
			link = acousticLink{score: min(1, score), count: 1}
		}
	}
	if a.window != b.window {
		sharedWindow := meetingDiarizationSpan{
			max(windows[a.window].audio.start, windows[b.window].audio.start),
			min(windows[a.window].audio.end, windows[b.window].audio.end),
		}
		if sharedWindow.end > sharedWindow.start {
			// 只有两窗都检测到的独占发言可增强时间匹配，避免把抢话的两个人串号。
			shared := speakerSpanOverlap(a.exclusive, b.exclusive)
			aMs, bMs := speakerSpansIn(a.exclusive, sharedWindow), speakerSpansIn(b.exclusive, sharedWindow)
			if shared >= 1500 && shared*5 >= max(aMs, bMs)*4 {
				link.score++
				link.count++
			}
		}
	}
	return link
}

func speakerSpansIn(spans []meetingDiarizationSpan, window meetingDiarizationSpan) int {
	var ms int
	for _, v := range spans {
		ms += max(0, min(v.end, window.end)-max(v.start, window.start))
	}
	return ms
}

func speakerSpanOverlap(a, b []meetingDiarizationSpan) int {
	ms := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		ms += max(0, min(a[i].end, b[j].end)-max(a[i].start, b[j].start))
		if a[i].end <= b[j].end {
			i++
		} else {
			j++
		}
	}
	return ms
}
