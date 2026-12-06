// Package holyarrs is a small client for the HolyArrs request ("ask") API.
// It knows HolyArrs' wire shapes and status vocabulary and nothing about
// Silo; the router package maps between the two.
//
// Wire shapes follow the HolyArrs source (app/backend/internal/requests),
// which is the source of truth where the OpenAPI document is incomplete.
package holyarrs

import "time"

// Ask kinds, as HolyArrs names them.
const (
	KindMovie = "movie"
	KindShow  = "show"
)

// Ask states (app/backend/internal/core/model AskAsked and friends).
const (
	StateAsked      = "asked"       // waiting for approval
	StateApproved   = "approved"    // HolyArrs is getting it
	StateTurnedDown = "turned_down" // declined (by a person or the streaming-services rule)
	StateAvailable  = "available"   // everything asked for is in the library
)

// Step kinds of an approved ask (requests.Step.Kind).
const (
	StepSearching      = "searching"
	StepDownloading    = "downloading"
	StepImporting      = "importing"
	StepWaitingOnAdmin = "waiting_on_admin"
	StepWaiting        = "waiting" // searched, nothing suitable found yet
	StepNotOut         = "not_out" // not released yet
	StepNotKept        = "not_kept"
)

// Built-in quality lines (requests.QualityStandard, requests.QualityFourK).
// Owner-added lines have ids starting with OwnQualityPrefix.
const (
	QualityStandard  = "standard"
	QualityFourK     = "4k"
	OwnQualityPrefix = "own-"
)

// AskBody is the POST /api/v1/asks body for a movie or a show. Quality picks
// a line by id; "4k" is the same as four_k: true. Seasons and episodes are
// never sent: the plugin asks for whole shows (supports_seasons is off).
type AskBody struct {
	ID      string `json:"id"`   // "tmdb:693134"; shows also take tvdb:, imdb:
	Kind    string `json:"kind"` // movie | show
	Quality string `json:"quality,omitempty"`
	// Follow is always false: the ask must not land on the integration
	// account's calendar.
	Follow bool `json:"follow"`
}

// Step says where an approved ask is (requests.Step).
type Step struct {
	Kind string `json:"kind"`
	// Text is the search's own words for why it waits. It can name
	// releases or indexers, so the plugin never forwards it.
	Text string `json:"text,omitempty"`
}

// Ask is the subset of HolyArrs' ask view (requests.View) the plugin reads.
type Ask struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	TMDBID       string     `json:"tmdb_id"`
	Ref          string     `json:"ref"` // the id it was added by, e.g. tmdb:1399
	Seasons      []int      `json:"seasons"`
	FourK        bool       `json:"four_k"`
	Quality      string     `json:"quality"`
	State        string     `json:"state"`
	StateLabel   string     `json:"state_label"`
	TitleID      *int64     `json:"title_id"`
	AutoApproved bool       `json:"auto_approved"`
	AvailableAt  *time.Time `json:"available_at"`
	Step         *Step      `json:"step"`
	// Problem says why an approved ask will not reach the library.
	Problem string `json:"problem"`
	// Adding: approved moments ago, title still being added.
	Adding bool `json:"adding"`
	Mine   bool `json:"mine"`
}

// AskResult is the envelope of POST /asks and POST /asks/{id}/approve.
type AskResult struct {
	Ask Ask `json:"ask"`
	// Joined: someone had asked already and the account was added to it.
	Joined bool `json:"joined"`
	// Already: the account had asked already (a retry).
	Already bool `json:"already"`
	// Notice is the approve route's remark when the picked quality was not
	// used or the title was skipped for a streaming service.
	Notice string `json:"notice"`
}

// askPage is the GET /api/v1/asks envelope.
type askPage struct {
	Asks  []Ask `json:"asks"`
	Total int   `json:"total"`
}

// Me is the subset of GET /api/v1/auth/me the plugin reads.
type Me struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	Via   string   `json:"via"` // api_key for a key
	Role  string   `json:"role"`
	Perms []string `json:"perms"` // effective permissions
}

// HolyArrs permissions the plugin cares about (webserver.Perm values).
const (
	PermAsk              = "ask"
	PermAskFourK         = "ask_four_k"
	PermApprove          = "approve"
	PermAutoApprove      = "auto_approve"
	PermAutoApproveFourK = "auto_approve_four_k"
)

// Has reports whether the account holds perm.
func (m *Me) Has(perm string) bool {
	for _, p := range m.Perms {
		if p == perm {
			return true
		}
	}
	return false
}

// QualityChoice is one quality line an account may ask for
// (requests.QualityChoice). Name is empty for a built-in line the owner did
// not rename. Extra lines are kept as their own copy, as the 4K line is.
type QualityChoice struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Extra bool   `json:"extra"`
}

// Label is the line's name as people see it.
func (q QualityChoice) Label() string {
	if q.Name != "" {
		return q.Name
	}
	switch q.ID {
	case QualityStandard:
		return "Standard"
	case QualityFourK:
		return "4K"
	}
	return q.ID
}

// Limit is the subset of GET /api/v1/asks/limit the plugin reads: the
// quality lines the account may pick, per kind.
type Limit struct {
	Qualities struct {
		Movie []QualityChoice `json:"movie"`
		Show  []QualityChoice `json:"show"`
	} `json:"qualities"`
}

// Lines returns the account's quality lines for an ask kind.
func (l *Limit) Lines(kind string) []QualityChoice {
	if kind == KindShow {
		return l.Qualities.Show
	}
	return l.Qualities.Movie
}

// Line finds a quality line of kind by id.
func (l *Limit) Line(kind, id string) (QualityChoice, bool) {
	for _, q := range l.Lines(kind) {
		if q.ID == id {
			return q, true
		}
	}
	return QualityChoice{}, false
}

// PickRules is one set of HolyArrs Pick rules (downloads.PickRulesView): the
// quality profile that decides which releases are grabbed. Kinds lists movie,
// show or music; older presets may list none.
type PickRules struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	Kinds  []string `json:"kinds"`
	Preset bool     `json:"preset"`
}

// Fits reports whether the rules can be used for an ask kind: never music
// rules for a movie or show, and rules that name kinds must name this one.
func (p PickRules) Fits(kind string) bool {
	if len(p.Kinds) == 0 {
		return true
	}
	for _, k := range p.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// pickRulesPage is the GET /api/v1/pick-rules envelope.
type pickRulesPage struct {
	PickRules []PickRules `json:"pick_rules"`
}

// ApproveBody is the POST /api/v1/asks/{id}/approve body. Zero fields are left
// out, so HolyArrs applies its request settings.
type ApproveBody struct {
	PickRulesID int64 `json:"pick_rules_id,omitempty"`
}

// PermManageLibrary is needed to list Pick rules.
const PermManageLibrary = "manage_library"
