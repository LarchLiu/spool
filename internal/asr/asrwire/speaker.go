// Package asrwire defines the private protocol between the ASR manager and
// the optional native speaker embedding executable. It must not import a loader.
package asrwire

const (
	HelperName       = "spool-asr-helper"
	Version          = "spool-asr-helper/1\n"
	ProbeOK          = "spool-asr-helper/1 probe-ok\n"
	MaxBatch         = 16
	MaxDim           = 1024
	MaxInput         = 128 << 10
	ExitInvalidInput = 2
	ExitUnavailable  = 3
)

type Request struct {
	Library string
	Model   string
	WAVs    []string
}
