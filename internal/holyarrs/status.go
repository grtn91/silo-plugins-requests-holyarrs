package holyarrs

// Silo's host-normalized target statuses (request_router.v1
// FulfillmentTarget.status / TargetStatus.status). Silo treats completed and
// failed as final and stops polling the target.
const (
	SiloQueued      = "queued"
	SiloDownloading = "downloading"
	SiloCompleted   = "completed"
	SiloFailed      = "failed"
)

// Wording is a short label and a one-sentence detail for requesters. Values
// stay within the SDK's limits (24 and 140 characters) and never name
// releases, indexers, download clients or paths.
type Wording struct {
	Label  string
	Detail string
}

// Mapped is an ask's state in Silo's terms.
type Mapped struct {
	Status string
	// External is HolyArrs' own state, kept for display: the ask state, and
	// for an approved ask its step ("approved/downloading").
	External string
	// Message is a line for admins; empty when the status says it all.
	Message string
	// Wording describes a queued or downloading target to requesters; nil
	// keeps the manifest's wording for the status.
	Wording *Wording
}

// MapStatus maps an ask onto Silo's status vocabulary.
//
// Only HolyArrs' own end states are final: available (completed), turned
// down, and the approved asks HolyArrs itself shows as Failed (a problem, or
// no title once adding has had its time). Waiting for a release, a release
// date or an admin's choice stays queued, so Silo keeps polling.
func MapStatus(a *Ask) Mapped {
	switch a.State {
	case StateAvailable:
		return Mapped{Status: SiloCompleted, External: StateAvailable}
	case StateTurnedDown:
		return Mapped{Status: SiloFailed, External: StateTurnedDown, Message: "turned down in HolyArrs"}
	case StateAsked:
		return Mapped{Status: SiloQueued, External: StateAsked, Message: "waiting for approval in HolyArrs",
			Wording: &Wording{Label: "Awaiting approval", Detail: "Waiting for approval in HolyArrs."}}
	case StateApproved:
		return mapApproved(a)
	}
	// A state this plugin does not know: keep polling rather than guess.
	return Mapped{Status: SiloQueued, External: a.State}
}

func mapApproved(a *Ask) Mapped {
	if a.Problem != "" {
		return Mapped{Status: SiloFailed, External: StateApproved + "/problem", Message: "HolyArrs: " + clean(a.Problem)}
	}
	if a.TitleID == nil {
		if a.Adding {
			return Mapped{Status: SiloQueued, External: StateApproved + "/adding",
				Wording: &Wording{Label: "Adding", Detail: "HolyArrs is adding it to its library."}}
		}
		// HolyArrs shows this as Failed: approved, but the title never
		// made it into its library.
		return Mapped{Status: SiloFailed, External: StateApproved + "/not_added",
			Message: "HolyArrs approved the request but could not add the title to its library"}
	}
	if a.Step == nil {
		// Nothing left to get; HolyArrs marks the ask available on its
		// next readiness check.
		return Mapped{Status: SiloQueued, External: StateApproved}
	}
	ext := StateApproved + "/" + a.Step.Kind
	switch a.Step.Kind {
	case StepDownloading:
		return Mapped{Status: SiloDownloading, External: ext}
	case StepImporting:
		return Mapped{Status: SiloDownloading, External: ext,
			Wording: &Wording{Label: "Importing", Detail: "HolyArrs is moving the files into its library."}}
	case StepSearching:
		return Mapped{Status: SiloQueued, External: ext,
			Wording: &Wording{Label: "Searching", Detail: "HolyArrs is looking for a release."}}
	case StepWaiting:
		return Mapped{Status: SiloQueued, External: ext,
			Wording: &Wording{Label: "Waiting for a release", Detail: "HolyArrs has not found a suitable release yet and keeps looking."}}
	case StepNotOut:
		return Mapped{Status: SiloQueued, External: ext,
			Wording: &Wording{Label: "Not out yet", Detail: "HolyArrs gets it once it is released."}}
	case StepWaitingOnAdmin:
		return Mapped{Status: SiloQueued, External: ext, Message: "a HolyArrs admin needs to make a decision",
			Wording: &Wording{Label: "Needs an admin", Detail: "A HolyArrs admin needs to make a choice before it continues."}}
	case StepNotKept:
		// Not final: an admin can switch monitoring back on in HolyArrs.
		return Mapped{Status: SiloQueued, External: ext,
			Message: "part of this request is not monitored in HolyArrs, so nothing looks for it",
			Wording: &Wording{Label: "Not monitored", Detail: "Part of it is not monitored in HolyArrs, so it will not be fetched until an admin turns it on."}}
	}
	return Mapped{Status: SiloQueued, External: ext}
}
