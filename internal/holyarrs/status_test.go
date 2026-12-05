package holyarrs

import (
	"strings"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
)

func TestMapStatus(t *testing.T) {
	title := int64(5)
	approved := func(step string) *Ask {
		a := &Ask{State: StateApproved, TitleID: &title}
		if step != "" {
			a.Step = &Step{Kind: step, Text: "no release from indexer FooTracker"}
		}
		return a
	}
	cases := []struct {
		name     string
		ask      *Ask
		status   string
		external string
		wording  bool
	}{
		{"pending approval", &Ask{State: StateAsked}, SiloQueued, "asked", true},
		{"approved, nothing left", approved(""), SiloQueued, "approved", false},
		{"searching", approved(StepSearching), SiloQueued, "approved/searching", true},
		{"waiting for a release", approved(StepWaiting), SiloQueued, "approved/waiting", true},
		{"not out yet", approved(StepNotOut), SiloQueued, "approved/not_out", true},
		{"waiting on admin", approved(StepWaitingOnAdmin), SiloQueued, "approved/waiting_on_admin", true},
		{"downloading", approved(StepDownloading), SiloDownloading, "approved/downloading", false},
		{"importing", approved(StepImporting), SiloDownloading, "approved/importing", true},
		{"not kept is not final", approved(StepNotKept), SiloQueued, "approved/not_kept", true},
		{"unknown step", approved("teleporting"), SiloQueued, "approved/teleporting", false},
		{"adding", &Ask{State: StateApproved, Adding: true}, SiloQueued, "approved/adding", true},
		{"never added", &Ask{State: StateApproved}, SiloFailed, "approved/not_added", false},
		{"problem", &Ask{State: StateApproved, TitleID: &title, Problem: "It was deleted from the Library after it was approved."}, SiloFailed, "approved/problem", false},
		{"available", &Ask{State: StateAvailable}, SiloCompleted, "available", false},
		{"turned down", &Ask{State: StateTurnedDown}, SiloFailed, "turned_down", false},
		{"unknown state", &Ask{State: "frozen"}, SiloQueued, "frozen", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := MapStatus(c.ask)
			if m.Status != c.status || m.External != c.external || (m.Wording != nil) != c.wording {
				t.Fatalf("got %+v", m)
			}
			if c.status == SiloFailed && m.Message == "" {
				t.Fatal("a failure needs a message")
			}
			if m.Wording != nil {
				w := &pluginv1.RequestStatusWording{Label: m.Wording.Label, Detail: m.Wording.Detail}
				if err := manifest.ValidateRequestStatusWording(w); err != nil {
					t.Fatalf("wording breaks the SDK limits: %v", err)
				}
			}
			// The search's own words can name indexers; they never leave.
			for _, s := range []string{m.Message, m.External} {
				if c.ask.Step != nil && s != "" && strings.Contains(s, "FooTracker") {
					t.Fatalf("step text leaked: %q", s)
				}
			}
		})
	}
}
