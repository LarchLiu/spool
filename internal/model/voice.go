package model

const (
	MaxVoiceDurationMs = 120_000
	MaxVoiceBytes      = 4 * 1024 * 1024
	MinVoicePeaks      = 8
	MaxVoicePeaks      = 64
	DefaultVoicePeaks  = 40
)

// VoiceMessage describes a persisted voice recording attached to a user input.
// The transcribed prompt itself is stored as the normal user text part.
type VoiceMessage struct {
	ID         string `json:"id"`
	URL        string `json:"url,omitempty"`
	MediaType  string `json:"media_type"`
	Size       int    `json:"size,omitempty"`
	DurationMs int    `json:"duration_ms"`
	Waveform   []int  `json:"waveform,omitempty"`
	Language   string `json:"language,omitempty"`
}

func (v *VoiceMessage) Clone() *VoiceMessage {
	if v == nil {
		return nil
	}
	copy := *v
	if v.Waveform != nil {
		copy.Waveform = append([]int(nil), v.Waveform...)
	}
	return &copy
}
