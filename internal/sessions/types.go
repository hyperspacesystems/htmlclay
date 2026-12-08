// Package sessions discovers the agent sessions running on this machine and
// relays one host-written message into one of them. It reads only the layout
// each agent keeps in the person's home folder, and it never puts anything a
// page wrote into a prompt or an argument.
package sessions

import (
	"context"
	"regexp"
	"time"
)

// Kind is the agent program a session belongs to.
type Kind string

const (
	KindClaude Kind = "claude"
	KindAgy    Kind = "agy"
)

var uuidRe = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// ValidUUID reports whether id is the lowercase UUID shape both agents name a
// session with. Every id that reaches a command line or a path is checked here
// first.
func ValidUUID(id string) bool { return uuidRe.MatchString(id) }

// ValidKind reports whether k names an agent program this package knows.
func ValidKind(k Kind) bool { return k == KindClaude || k == KindAgy }

// LabelFor is the name a person sees for an agent program.
func LabelFor(k Kind) string {
	switch k {
	case KindClaude:
		return "Claude Code"
	case KindAgy:
		return "Antigravity"
	}
	return "Agent"
}

// Session is one agent session as discovery found it.
type Session struct {
	Kind      Kind
	ID        string
	Name      string
	Cwd       string
	Socket    string
	PID       int
	Live      bool
	Busy      bool
	Resumable bool
	UpdatedAt time.Time
}

// Delivery is what one relay did: the way it reached the session and the name
// a person sees for the program that took it.
type Delivery struct {
	Via    string
	Target string
	Busy   bool
}

// Source lists the sessions one agent program has on this machine.
type Source interface {
	Kind() Kind
	List(ctx context.Context) ([]Session, error)
	Get(ctx context.Context, id string) (Session, bool)
}

// Transport relays one message into one session.
type Transport interface {
	Deliver(ctx context.Context, s Session, text string) (Delivery, error)
}

// DeliveryError is a relay that did not happen, with the code the host answers
// and the sentence it shows.
type DeliveryError struct {
	Code    string
	Message string
}

func (e *DeliveryError) Error() string { return e.Message }
