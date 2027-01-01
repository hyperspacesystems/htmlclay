package htmlfileapps

// AIRead is what the person's own AI tool found in an HTML file from
// elsewhere, shown on its install question beside the address list. It is
// advice: it is never stored, and it grants and refuses nothing. Findings
// hold only problems Hyperclay Desktop confirmed (the host is written on the cited
// line); the sheets word each one in Hyperclay Desktop's own sentence for its kind.
// Engine names the AI tool that read the file, so a line can say which one.
type AIRead struct {
	State    string      `json:"state"`
	Reason   string      `json:"reason,omitempty"`
	Engine   string      `json:"engine,omitempty"`
	Findings []AIFinding `json:"findings,omitempty"`
}

// AIFinding is one confirmed problem: its kind, the host it names, and the
// 1-based line of the file that host is written on.
type AIFinding struct {
	Kind string `json:"kind"`
	Host string `json:"host"`
	Line int    `json:"line"`
}

// The states of an AI read.
const (
	AIReadRunning = "running"
	AIReadDone    = "done"
	AIReadFailed  = "failed"
)

// Why an AI read failed: no AI tool (Claude Code, Codex or Gemini) on this
// computer, a file too large to read, or a read that did not finish (an error, a
// refusal, a timeout, or an answer not in the asked form).
const (
	AIReadNoTool       = "noTool"
	AIReadTooLarge     = "tooLarge"
	AIReadDidNotFinish = "failed"
)
