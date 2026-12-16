package agent

// agentProcessControl manages an owned command independently of its protocol.
type agentProcessControl struct {
	started   func() error
	stop      func() error
	interrupt func() error
}
