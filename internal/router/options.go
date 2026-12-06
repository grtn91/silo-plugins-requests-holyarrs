package router

import (
	"context"
	"fmt"
	"strconv"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"

	"github.com/grtn91/silo-plugins-requests-holyarrs/internal/holyarrs"
)

// lookupContext bounds optional lookups (form options, save-time checks) so
// an unreachable HolyArrs cannot use up the host's RPC deadline: at most ten
// seconds, and at most half of what the caller has left.
func lookupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	budget := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	return context.WithTimeout(ctx, budget)
}

// kinds are the HolyArrs ask kinds the plugin requests, in form order.
var kinds = []string{holyarrs.KindMovie, holyarrs.KindShow}

// kindsWith lists the kinds whose lines include id.
func kindsWith(l *holyarrs.Limit, id string) (out []string) {
	for _, k := range kinds {
		if _, ok := l.Line(k, id); ok {
			out = append(out, k)
		}
	}
	return out
}

// lineLabel names a line for a select: its name, and the kind it is limited
// to when the account may use it for only one.
func lineLabel(q holyarrs.QualityChoice, ks []string) string {
	label := q.Label()
	if len(ks) == 1 {
		if ks[0] == holyarrs.KindMovie {
			return label + " (movies only)"
		}
		return label + " (series only)"
	}
	return label
}

// qualityOptions builds the dynamic options for the two quality selects
// from the lines the account may ask for. HD lists every line but 4K; 4K
// lists the lines kept as their own copy. Every value is non-empty, so Silo's
// route editor can show it.
func qualityOptions(l *holyarrs.Limit) map[string]*pluginv1.ConfigOptionList {
	hd := &pluginv1.ConfigOptionList{}
	fourK := &pluginv1.ConfigOptionList{}
	seen := map[string]bool{}
	for _, k := range kinds {
		for _, q := range l.Lines(k) {
			if seen[q.ID] || !validQualityID(q.ID) {
				continue
			}
			seen[q.ID] = true
			opt := &pluginv1.ConfigOption{Value: q.ID, Label: lineLabel(q, kindsWith(l, q.ID))}
			if q.ID != holyarrs.QualityFourK {
				hd.Options = append(hd.Options, opt)
			}
			if q.Extra {
				fourK.Options = append(fourK.Options, opt)
			}
		}
	}
	out := map[string]*pluginv1.ConfigOptionList{}
	if len(hd.Options) > 0 {
		out[keyHDQuality] = hd
	}
	if len(fourK.Options) > 0 {
		out[keyFourKQuality] = fourK
	}
	return out
}

// qualityErrors checks the configured lines against the lines the account
// may ask for. A line the account may use for only one kind is accepted (a
// route can override it per media type); one it may use for neither, or a 4K
// line that is not kept as its own copy, is an error.
func qualityErrors(l *holyarrs.Limit, conn Connection) map[string]string {
	out := map[string]string{}
	if len(kindsWith(l, conn.HDQuality)) == 0 {
		out[keyHDQuality] = fmt.Sprintf("hd_quality: the HolyArrs account may not ask for the %q quality; pick one of its qualities", conn.HDQuality)
	}
	if !conn.Supports4K {
		return out
	}
	ks := kindsWith(l, conn.FourKQuality)
	if len(ks) == 0 {
		msg := fmt.Sprintf("fourk_quality: the HolyArrs account may not ask for the %q quality", conn.FourKQuality)
		if conn.FourKQuality == holyarrs.QualityFourK {
			msg += "; give it the ask_four_k permission and set up 4K in HolyArrs, or turn off 4K for this connection"
		}
		out[keyFourKQuality] = msg
		return out
	}
	for _, k := range ks {
		if q, _ := l.Line(k, conn.FourKQuality); !q.Extra {
			out[keyFourKQuality] = fmt.Sprintf("fourk_quality: HolyArrs keeps %q on the main copy, not as a copy of its own, so it cannot hold 4K requests", conn.FourKQuality)
			break
		}
	}
	return out
}

// pickRulesOptions builds the Pick rules selects: "HolyArrs default" first,
// then every set of rules that fits the field's kind, by id.
func pickRulesOptions(rules []holyarrs.PickRules) map[string]*pluginv1.ConfigOptionList {
	out := map[string]*pluginv1.ConfigOptionList{}
	for _, f := range pickRulesFields {
		list := &pluginv1.ConfigOptionList{Options: []*pluginv1.ConfigOption{{Value: pickRulesDefault, Label: "HolyArrs default"}}}
		for _, p := range rules {
			if p.ID > 0 && p.Fits(f.kind) {
				list.Options = append(list.Options, &pluginv1.ConfigOption{Value: strconv.FormatInt(p.ID, 10), Label: p.Name})
			}
		}
		out[f.key] = list
	}
	return out
}

// pickRulesErrors checks each chosen Pick rules id against HolyArrs': it must
// exist and fit the field's kind. HolyArrs would otherwise refuse the
// approval and put the request back to waiting.
func pickRulesErrors(rules []holyarrs.PickRules, conn Connection) map[string]string {
	out := map[string]string{}
	for _, f := range pickRulesFields {
		id := conn.PickRules[f.kind]
		if id == 0 {
			continue
		}
		var found *holyarrs.PickRules
		for i := range rules {
			if rules[i].ID == id {
				found = &rules[i]
			}
		}
		switch {
		case found == nil:
			out[f.key] = fmt.Sprintf("%s: HolyArrs has no Pick rules with id %d", f.key, id)
		case !found.Fits(f.kind):
			out[f.key] = fmt.Sprintf("%s: HolyArrs' Pick rules %q are not for %ss", f.key, found.Name, f.kind)
		}
	}
	return out
}

// hasPickRules reports whether the connection picks any Pick rules.
func (c Connection) hasPickRules() bool {
	return len(c.PickRules) > 0
}
