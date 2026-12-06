// Package router implements the request_router.v1 RPCs over HolyArrs' native
// request ("ask") API. The Server holds no state and stores no credentials;
// every call carries its own connections.
package router

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"

	"github.com/grtn91/silo-plugins-requests-holyarrs/internal/holyarrs"
)

// Server implements the request_router.v1 RPCs. It is stateless.
type Server struct {
	pluginv1.UnimplementedRequestRouterServer
}

// New returns a ready-to-serve request router.
func New() *Server { return &Server{} }

// title is the HolyArrs identity of a Silo request.
type title struct {
	kind  string         // holyarrs.KindMovie | holyarrs.KindShow
	id    string         // the id sent to HolyArrs, e.g. tmdb:693134
	match holyarrs.Match // how to recognise its asks (Quality unset)
}

var (
	digits = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)
	imdbID = regexp.MustCompile(`^tt[0-9]{1,12}$`)
)

// titleOf translates the Silo descriptor. Movies need a TMDB id (HolyArrs asks
// for movies by TMDB only). Series prefer TMDB and fall back to TVDB, then
// IMDb, all of which HolyArrs accepts for shows and Silo sends with the same
// meaning ("tvdb" a TVDB series id, "imdb" a tt-prefixed IMDb id).
func titleOf(d *pluginv1.RequestDescriptor) (title, error) {
	ids := d.GetExternalIds()
	tmdb := strings.TrimSpace(ids["tmdb"])
	if !digits.MatchString(tmdb) {
		tmdb = ""
	}
	switch d.GetMediaType() {
	case "movie":
		if tmdb == "" {
			return title{}, errors.New("request has no TMDB id; HolyArrs asks for movies by TMDB id")
		}
		ref := "tmdb:" + tmdb
		return title{kind: holyarrs.KindMovie, id: ref, match: holyarrs.Match{Kind: holyarrs.KindMovie, TMDBID: tmdb, Refs: []string{ref}}}, nil
	case "series":
		var refs []string
		if tmdb != "" {
			refs = append(refs, "tmdb:"+tmdb)
		}
		if v := strings.TrimSpace(ids["tvdb"]); digits.MatchString(v) {
			refs = append(refs, "tvdb:"+v)
		}
		if v := strings.TrimSpace(ids["imdb"]); imdbID.MatchString(v) {
			refs = append(refs, "imdb:"+v)
		}
		if len(refs) == 0 {
			return title{}, errors.New("request has no TMDB, TVDB or IMDb id for HolyArrs to find the series by")
		}
		return title{kind: holyarrs.KindShow, id: refs[0], match: holyarrs.Match{Kind: holyarrs.KindShow, TMDBID: tmdb, Refs: refs}}, nil
	}
	return title{}, fmt.Errorf("HolyArrs requests support movies and series, not %q", d.GetMediaType())
}

// Time budgets. The host bounds each router RPC (60 seconds today); a write
// gets at most two thirds of what is left so a reconcile can still run when
// the write's answer is lost.
const (
	maxWrite = 45 * time.Second
	maxRead  = 10 * time.Second
)

func budget(ctx context.Context, most time.Duration, share float64) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return min(most, time.Duration(float64(time.Until(deadline))*share))
	}
	return most
}

func withBudget(ctx context.Context, most time.Duration, share float64) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, budget(ctx, most, share))
}

// Fulfill asks HolyArrs for the title once per (connection, quality) and
// returns one target each. Targets run concurrently and are contained: one
// failing quality or connection never affects the others.
func (s *Server) Fulfill(ctx context.Context, req *pluginv1.FulfillRequest) (*pluginv1.FulfillResponse, error) {
	t, err := titleOf(req.GetRequest())
	if err != nil {
		// One request-level failure, not N identical per-target failures.
		return &pluginv1.FulfillResponse{Message: err.Error()}, nil
	}
	type job struct {
		conn Connection
		q    *pluginv1.RequestedQuality
	}
	var jobs []job
	for _, c := range req.GetConnections() {
		conn := connectionFromRouter(c)
		for _, q := range req.GetQualities() {
			if q.GetIs4K() && !conn.Supports4K {
				continue // this connection does not take 4K; never fall back to HD
			}
			jobs = append(jobs, job{conn, q})
		}
	}
	if len(jobs) == 0 {
		return &pluginv1.FulfillResponse{Message: "no HolyArrs connection handles the requested qualities"}, nil
	}
	targets := make([]*pluginv1.FulfillmentTarget, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() {
			targets[i] = fulfillOne(ctx, j.conn, j.q, t)
		})
	}
	wg.Wait()
	return &pluginv1.FulfillResponse{Targets: targets}, nil
}

// fulfillOne submits one (connection, quality) target.
func fulfillOne(ctx context.Context, conn Connection, q *pluginv1.RequestedQuality, t title) *pluginv1.FulfillmentTarget {
	target := &pluginv1.FulfillmentTarget{Quality: q.GetId(), ConnectionId: conn.ID}
	fail := func(msg string) *pluginv1.FulfillmentTarget {
		target.Status = holyarrs.SiloFailed
		target.Message = msg
		return target
	}
	if errs := conn.FieldErrors(); len(errs) > 0 {
		return fail(joinFieldErrors(errs))
	}
	if err := checkBaseURL(conn.BaseURL); err != nil {
		return fail(err.Error())
	}
	if strings.TrimSpace(conn.APIKey) == "" {
		return fail("the connection has no API key")
	}
	client := holyarrs.New(conn.BaseURL, conn.APIKey)
	line := conn.QualityFor(q.GetIs4K())
	m := t.match
	m.Quality = line

	cctx, cancel := withBudget(ctx, maxWrite, 2.0/3)
	res, err := client.CreateAsk(cctx, holyarrs.AskBody{ID: t.id, Kind: t.kind, Quality: line, Follow: false})
	cancel()

	var ask *holyarrs.Ask
	var notes []string
	switch {
	case err == nil && res.Ask.ID > 0:
		if !askFits(res, m) {
			return fail(fmt.Sprintf("HolyArrs answered with request %d, which is not for this title in the %q quality", res.Ask.ID, line))
		}
		ask = &res.Ask
		if res.Joined || res.Already {
			notes = append(notes, "joined an existing HolyArrs request")
		}
	case err == nil:
		// 2xx without an ask id: find what HolyArrs made rather than
		// queue a target that cannot be tracked.
		found, ferr := client.FindExistingAsk(ctx, m)
		if ferr != nil {
			return fail("HolyArrs accepted the request but returned no request id, and no matching request could be found")
		}
		ask = found
	default:
		code, body, isStatus := holyarrs.ParseError(err)
		switch {
		case isStatus && code == http.StatusConflict && body.InLibrary:
			if body.Ready {
				// Nothing to get, so HolyArrs made no ask: report it done
				// without an id rather than invent one.
				target.Status = holyarrs.SiloCompleted
				target.ExternalStatus = holyarrs.StateAvailable
				target.Message = "already in HolyArrs' library"
				if body.Server != "" {
					target.Message = "already available on a media server HolyArrs knows"
				}
				return target
			}
			found, ferr := client.FindExistingAsk(ctx, m)
			if ferr != nil {
				// HolyArrs is already getting the title for its library
				// outside any ask. There is no request id to track; Silo's
				// library presence check completes the target once the
				// media arrives.
				target.Status = holyarrs.SiloQueued
				target.ExternalStatus = "in_library"
				target.Message = "HolyArrs already has this title in its library and is getting it; no HolyArrs request tracks it, so Silo completes it when the media reaches Silo's library"
				return target
			}
			ask = found
		case isStatus && code == http.StatusConflict:
			// A conflict is not automatically a duplicate: reuse only an
			// open or available ask for exactly this title and quality.
			found, ferr := client.FindExistingAsk(ctx, m)
			if ferr != nil {
				return fail(holyarrs.Describe(err))
			}
			ask = found
			notes = append(notes, "reused existing HolyArrs request")
		case holyarrs.IsAmbiguous(err):
			found, ferr := client.FindExistingAsk(ctx, m)
			if ferr != nil {
				return fail(holyarrs.Describe(err) + "; retrying is safe: HolyArrs joins an existing request instead of making another")
			}
			ask = found
			notes = append(notes, "recovered after an unclear answer from HolyArrs")
		default:
			return fail(holyarrs.Describe(err))
		}
	}

	rules := conn.PickRulesFor(ask)
	if ask.State == holyarrs.StateAsked && conn.AutoApprove {
		var note string
		ask, note = approve(ctx, client, ask, rules)
		if note != "" {
			notes = append(notes, note)
		}
	} else if rules != 0 && ask.State != holyarrs.StateAsked && ask.State != holyarrs.StateTurnedDown {
		// Said, not hidden: the request runs on the rules it was approved with.
		notes = append(notes, rulesNotApplied(rules))
	}
	mapped := holyarrs.MapStatus(ask)
	target.ExternalId = strconv.FormatInt(ask.ID, 10)
	target.Status = mapped.Status
	target.ExternalStatus = mapped.External
	target.Message = joinMessages(append(notes, mapped.Message)...)
	target.Wording = wording(mapped)
	return target
}

// askFits validates the ask HolyArrs returned for a create: the same kind and
// title, and the requested copy. HolyArrs lets lines on the main copy share
// one open ask, so a joined ask may carry another main-copy line; a 4K target
// must always get a 4K ask and an HD target never one.
func askFits(res *holyarrs.AskResult, m holyarrs.Match) bool {
	a := res.Ask
	if a.Kind != m.Kind {
		return false
	}
	// A series asked by TVDB or IMDb only cannot be matched by TMDB id;
	// HolyArrs resolved the id itself, so the kind check has to do.
	if !m.Identifies(a) && m.TMDBID != "" {
		return false
	}
	if a.FourK != (m.Quality == holyarrs.QualityFourK) {
		return false
	}
	return a.Quality == m.Quality || res.Joined || res.Already
}

// approve approves a waiting ask: Silo already approved the request. It
// returns the ask as it now stands and a note when approval did not happen.
// Only asks seen waiting are approved: HolyArrs' approve route also
// re-approves turned-down asks, which would overrule a refusal.
//
// rules is the Pick rules id to approve with (0: HolyArrs' request settings).
func approve(ctx context.Context, client *holyarrs.Client, ask *holyarrs.Ask, rules int64) (*holyarrs.Ask, string) {
	actx, cancel := withBudget(ctx, maxWrite, 2.0/3)
	res, err := client.ApproveAsk(actx, ask.ID, holyarrs.ApproveBody{PickRulesID: rules})
	cancel()
	if err == nil && res.Ask.ID == ask.ID {
		if n := strings.TrimSpace(res.Notice); n != "" {
			return &res.Ask, "HolyArrs: " + n
		}
		return &res.Ask, ""
	}
	// Someone decided it first (409), or the answer was lost: read it again.
	// HolyArrs keeps adding an approved title after the caller hangs up.
	rctx, rcancel := withBudget(ctx, maxRead, 1)
	fresh, gerr := client.GetAsk(rctx, ask.ID)
	rcancel()
	if gerr == nil && fresh.ID == ask.ID {
		if fresh.State != holyarrs.StateAsked {
			if rules != 0 && fresh.State != holyarrs.StateTurnedDown {
				return fresh, rulesNotApplied(rules)
			}
			return fresh, ""
		}
		ask = fresh
	}
	why := "no usable answer"
	if err != nil {
		why = holyarrs.Describe(err)
	}
	return ask, "created in HolyArrs but not approved yet (" + why + "); approval is retried on the next status check"
}

// rulesNotApplied says chosen Pick rules could not be applied because
// HolyArrs had approved the request before the plugin could.
func rulesNotApplied(rules int64) string {
	return fmt.Sprintf("Pick rules %d were not applied: HolyArrs had already approved this request (auto-approval or an existing request), so it uses the rules it was approved with", rules)
}

// CheckStatus reads each target's ask and maps its state back. A waiting ask
// is approved when the connection auto-approves, so an approval that failed
// at Fulfill (HolyArrs says to approve again when its metadata server was
// slow) heals without an admin. Targets whose connection is missing, or
// whose read fails transiently, are left out so their last status stands.
func (s *Server) CheckStatus(ctx context.Context, req *pluginv1.CheckStatusRequest) (*pluginv1.CheckStatusResponse, error) {
	type connState struct {
		conn        Connection
		client      *holyarrs.Client
		unreachable bool
		me          *bool // nil: not asked yet
	}
	conns := map[string]*connState{}
	for _, c := range req.GetConnections() {
		conn := connectionFromRouter(c)
		if checkBaseURL(conn.BaseURL) != nil {
			continue
		}
		conns[conn.ID] = &connState{conn: conn, client: holyarrs.New(conn.BaseURL, conn.APIKey)}
	}
	// authenticated tells a 404 for a deleted ask from one for a wrong
	// key or URL: only an authenticated account's 404 means it is gone.
	authenticated := func(cs *connState) bool {
		if cs.me == nil {
			mctx, cancel := withBudget(ctx, maxRead, 0.5)
			_, err := cs.client.GetMe(mctx)
			cancel()
			ok := err == nil
			cs.me = &ok
		}
		return *cs.me
	}

	type pending struct {
		cs   *connState
		ask  *holyarrs.Ask
		slot int
	}
	var statuses []*pluginv1.TargetStatus
	var waiting []pending
	for _, ref := range req.GetTargets() {
		cs, ok := conns[ref.GetConnectionId()]
		if !ok || cs.unreachable {
			continue
		}
		id, err := strconv.ParseInt(ref.GetExternalId(), 10, 64)
		if err != nil || id <= 0 {
			continue // no ask tracks it; Silo's presence check completes it
		}
		rctx, cancel := withBudget(ctx, maxRead, 0.5)
		ask, err := cs.client.GetAsk(rctx, id)
		cancel()
		if err != nil {
			code := holyarrs.StatusCode(err)
			switch {
			case code == http.StatusNotFound && authenticated(cs):
				statuses = append(statuses, &pluginv1.TargetStatus{
					Quality: ref.GetQuality(), ConnectionId: ref.GetConnectionId(),
					Status: holyarrs.SiloFailed, ExternalStatus: "deleted",
					Message: "the request no longer exists in HolyArrs",
				})
			case code == 0:
				// Unreachable: skip this connection's other targets too.
				cs.unreachable = true
			}
			continue
		}
		if ask.ID != id {
			continue
		}
		statuses = append(statuses, statusOf(ref, ask, nil))
		if ask.State == holyarrs.StateAsked && cs.conn.AutoApprove {
			waiting = append(waiting, pending{cs, ask, len(statuses) - 1})
		}
	}
	// Approvals go last and only while time is left, so a slow HolyArrs
	// never costs the statuses already read.
	for _, p := range waiting {
		if budget(ctx, time.Hour, 1) < 15*time.Second {
			break
		}
		ask, note := approve(ctx, p.cs.client, p.ask, p.cs.conn.PickRulesFor(p.ask))
		ref := &pluginv1.TargetRef{Quality: statuses[p.slot].GetQuality(), ConnectionId: statuses[p.slot].GetConnectionId()}
		var notes []string
		if note != "" {
			notes = append(notes, note)
		}
		statuses[p.slot] = statusOf(ref, ask, notes)
	}
	return &pluginv1.CheckStatusResponse{Statuses: statuses}, nil
}

func statusOf(ref *pluginv1.TargetRef, ask *holyarrs.Ask, notes []string) *pluginv1.TargetStatus {
	mapped := holyarrs.MapStatus(ask)
	return &pluginv1.TargetStatus{
		Quality:        ref.GetQuality(),
		ConnectionId:   ref.GetConnectionId(),
		Status:         mapped.Status,
		ExternalStatus: mapped.External,
		Message:        joinMessages(append(notes, mapped.Message)...),
		Wording:        wording(mapped),
	}
}

// wording converts a mapped status's wording. Silo accepts wording only on
// queued and downloading targets.
func wording(m holyarrs.Mapped) *pluginv1.RequestStatusWording {
	if m.Wording == nil || (m.Status != holyarrs.SiloQueued && m.Status != holyarrs.SiloDownloading) {
		return nil
	}
	return &pluginv1.RequestStatusWording{Label: m.Wording.Label, Detail: m.Wording.Detail}
}

// TestConnection checks the base URL and API key against /auth/me, the
// account's permissions for what the connection is set to do, and the
// configured quality lines against those the account may ask for. It never
// submits a request and never returns a gRPC error.
func (s *Server) TestConnection(ctx context.Context, req *pluginv1.TestConnectionRequest) (*pluginv1.TestConnectionResponse, error) {
	conn := connectionFromRouter(req.GetConnection())
	failed := func(msg string) (*pluginv1.TestConnectionResponse, error) {
		return &pluginv1.TestConnectionResponse{Ok: false, Message: msg}, nil
	}
	if err := checkBaseURL(conn.BaseURL); err != nil {
		return failed(err.Error())
	}
	if errs := conn.FieldErrors(); len(errs) > 0 {
		return failed(joinFieldErrors(errs))
	}
	client := holyarrs.New(conn.BaseURL, conn.APIKey)
	me, err := client.GetMe(ctx)
	if err != nil {
		return failed(holyarrs.Describe(err))
	}
	if msg := permissionProblems(me, conn); msg != "" {
		return failed(msg)
	}
	limit, err := client.GetLimit(ctx)
	if err != nil {
		return failed("connected, but could not read the account's request qualities: " + holyarrs.Describe(err))
	}
	if errs := qualityErrors(limit, conn); len(errs) > 0 {
		return failed(joinFieldErrors(errs))
	}
	msg := fmt.Sprintf("connected to HolyArrs as %q", me.Name)
	if conn.hasPickRules() {
		rules, err := client.GetPickRules(ctx)
		switch {
		case err == nil:
			if errs := pickRulesErrors(rules, conn); len(errs) > 0 {
				return failed(joinFieldErrors(errs))
			}
		case holyarrs.StatusCode(err) == http.StatusForbidden:
			msg += "; the chosen Pick rules could not be checked: listing them needs the manage_library permission"
		default:
			return failed("connected, but could not read HolyArrs' Pick rules: " + holyarrs.Describe(err))
		}
		if me.Role == "owner" {
			msg += "; HolyArrs applies its own auto-approval to the owner's requests when its owner auto-approve setting is on, and then ignores the chosen Pick rules: use a dedicated account"
		}
	}
	return &pluginv1.TestConnectionResponse{Ok: true, Message: msg}, nil
}

// permissionProblems says what the account lacks for the connection's
// settings, or what it holds that would overrule them; "" when it fits.
func permissionProblems(me *holyarrs.Me, conn Connection) string {
	var missing []string
	if !me.Has(holyarrs.PermAsk) {
		missing = append(missing, holyarrs.PermAsk)
	}
	if conn.AutoApprove && !me.Has(holyarrs.PermApprove) {
		missing = append(missing, holyarrs.PermApprove)
	}
	if conn.Supports4K && !me.Has(holyarrs.PermAskFourK) {
		missing = append(missing, holyarrs.PermAskFourK)
	}
	if len(missing) > 0 {
		return fmt.Sprintf("the HolyArrs account %q lacks the %s permission(s) this connection needs", me.Name, strings.Join(missing, ", "))
	}
	// With auto-approve off, HolyArrs admins decide. An account that
	// auto-approves its own asks would approve them anyway. The owner's
	// auto-approval depends on a setting this key may not read, so the
	// check covers other accounts only.
	if !conn.AutoApprove && me.Role != "owner" && me.Has(holyarrs.PermAutoApprove) {
		return fmt.Sprintf("auto_approve is off, but the HolyArrs account %q has the auto_approve permission, so HolyArrs would approve its requests anyway; remove that permission or turn auto_approve on", me.Name)
	}
	// Chosen Pick rules are sent with the plugin's approval. HolyArrs' own
	// auto-approval runs first and takes its request settings instead.
	if conn.hasPickRules() && me.Role != "owner" && me.Has(holyarrs.PermAutoApprove) {
		return fmt.Sprintf("Pick rules are chosen, but the HolyArrs account %q has the auto_approve permission, so HolyArrs approves its requests itself with its default Pick rules; remove that permission so the plugin approves them", me.Name)
	}
	return ""
}

// ListConfigOptions fills the quality selects from the lines the account may
// ask for. An unreachable HolyArrs gets no options, and the form falls back
// to each field's static options.
func (s *Server) ListConfigOptions(ctx context.Context, req *pluginv1.ListConfigOptionsRequest) (*pluginv1.ListConfigOptionsResponse, error) {
	conn := connectionFromRouter(req.GetConnection())
	if checkBaseURL(conn.BaseURL) != nil || strings.TrimSpace(conn.APIKey) == "" {
		return &pluginv1.ListConfigOptionsResponse{}, nil
	}
	ctx, cancel := lookupContext(ctx)
	defer cancel()
	client := holyarrs.New(conn.BaseURL, conn.APIKey)
	out := map[string]*pluginv1.ConfigOptionList{}
	if limit, err := client.GetLimit(ctx); err == nil {
		maps.Copy(out, qualityOptions(limit))
	}
	// Listing Pick rules needs manage_library; without it the selects keep
	// their static "HolyArrs default" option.
	if rules, err := client.GetPickRules(ctx); err == nil {
		maps.Copy(out, pickRulesOptions(rules))
	}
	return &pluginv1.ListConfigOptionsResponse{OptionsByField: out}, nil
}

// Validate checks the config at save time: field types and quality ids
// always; the base URL's form; and, when HolyArrs answers, the lines against
// the account's. An unreachable HolyArrs does not block saving; Fulfill and
// TestConnection check again.
func (s *Server) Validate(ctx context.Context, req *pluginv1.ValidateRequest) (*pluginv1.ValidateResponse, error) {
	conn := connectionFromRouter(req.GetConnection())
	out := &pluginv1.ValidateResponse{FieldErrors: conn.FieldErrors()}
	baseOK := true
	if strings.TrimSpace(conn.BaseURL) != "" {
		if err := checkBaseURL(conn.BaseURL); err != nil {
			out.FormError = err.Error()
			baseOK = false
		}
	}
	if baseOK && conn.BaseURL != "" && strings.TrimSpace(conn.APIKey) != "" {
		lctx, cancel := lookupContext(ctx)
		client := holyarrs.New(conn.BaseURL, conn.APIKey)
		found := map[string]string{}
		if limit, err := client.GetLimit(lctx); err == nil {
			maps.Copy(found, qualityErrors(limit, conn))
		}
		if conn.hasPickRules() {
			if rules, err := client.GetPickRules(lctx); err == nil {
				maps.Copy(found, pickRulesErrors(rules, conn))
			}
		}
		cancel()
		for k, v := range found {
			if _, ok := out.FieldErrors[k]; !ok {
				out.FieldErrors[k] = v
			}
		}
	}
	if len(out.FieldErrors) == 0 {
		out.FieldErrors = nil
	}
	return out, nil
}

// joinFieldErrors joins field errors in a stable order.
func joinFieldErrors(errs map[string]string) string {
	keys := make([]string, 0, len(errs))
	for k := range errs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	msgs := make([]string, 0, len(keys))
	for _, k := range keys {
		msgs = append(msgs, errs[k])
	}
	return strings.Join(msgs, "; ")
}

// joinMessages joins the non-empty messages.
func joinMessages(msgs ...string) string {
	var out []string
	for _, m := range msgs {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return strings.Join(out, "; ")
}
