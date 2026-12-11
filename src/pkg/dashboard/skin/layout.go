package skin

import (
	"maps"
	"slices"
)

// layout.go compiles a skin's spec.layouts into the layout snapshot the
// dashboard applies (RFC #22969 S-17). The snapshot is the same shape
// dashboardApplySnapshotState in static-src/js/layout.js consumes — {v,
// layout:{v,main}, collapsed, hidden} — extended with the span, region and
// widget preferences the skin system adds. Compile is presentation only: it
// reorders, collapses and hides sections; it never changes permissions.
//
// Merge order (RFC section 3): template → skin base → skin form-factor block
// → viewer tweaks. The compile here stops at the form-factor block; the
// browser layers the viewer's own tweaks on top of the applied snapshot.

// SnapshotLayoutVersion mirrors DASHBOARD_LAYOUT_SNAPSHOT_VERSION in
// static-src/js/layout.js.
const SnapshotLayoutVersion = 1

// LayoutSnapshot is the compiled layout document GET /api/skin/layout serves
// and the browser applies with dashboardApplySnapshotState.
type LayoutSnapshot struct {
	V int `json:"v"`
	// Layout is the section order; unlisted sections keep template order
	// unless Only is set.
	Layout SnapshotMain `json:"layout"`
	// Collapsed names the sections that start collapsed.
	Collapsed map[string]bool `json:"collapsed"`
	// Hidden names the sections hidden from the dashboard.
	Hidden map[string]bool `json:"hidden"`
	// Spans maps a section to its grid span (full, half, third).
	Spans map[string]string `json:"spans,omitempty"`
	// Regions maps a region name (aside) to the sections placed in it.
	Regions map[string][]string `json:"regions,omitempty"`
	// Widgets carries the widget preferences (chart kind overrides) the
	// browser resolves through the widget registry.
	Widgets map[string]WidgetPrefs `json:"widgets,omitempty"`
	// Only reports that the skin listed the only sections that show.
	Only bool `json:"only,omitempty"`
}

// SnapshotMain is the order list inside a LayoutSnapshot.
type SnapshotMain struct {
	V    int      `json:"v"`
	Main []string `json:"main"`
}

// CompileLayout merges a skin's base and form-factor layouts for surface
// into the snapshot the dashboard applies. A skin with no layout for the
// surface compiles to the template order with nothing hidden, collapsed,
// spanned or regioned — the identity snapshot, so applying it changes
// nothing (gate G1).
func CompileLayout(s Skin, surface, ff string) LayoutSnapshot {
	base := s.Spec.Layouts[surface]["base"]
	var block Layout
	if ff != "" && ff != "base" {
		block = s.Spec.Layouts[surface][ff]
	}
	merged := mergeLayout(base, block)
	return compileMerged(merged)
}

// mergeLayout overlays a form-factor block on the base layout: the block's
// order replaces the base order, its hide and collapse lists add to the
// base's, and its spans, regions and widgets win per key.
func mergeLayout(base, block Layout) Layout {
	out := Layout{
		Order:    slices.Clone(base.Order),
		Hide:     slices.Clone(base.Hide),
		Collapse: slices.Clone(base.Collapse),
		Only:     base.Only,
	}
	if len(block.Order) > 0 {
		out.Order = slices.Clone(block.Order)
	}
	out.Hide = append(out.Hide, block.Hide...)
	out.Collapse = append(out.Collapse, block.Collapse...)
	if block.Only {
		out.Only = true
	}
	if len(base.Spans) > 0 || len(block.Spans) > 0 {
		out.Spans = maps.Clone(base.Spans)
		if out.Spans == nil {
			out.Spans = map[string]string{}
		}
		maps.Copy(out.Spans, block.Spans)
	}
	if len(base.Regions) > 0 || len(block.Regions) > 0 {
		out.Regions = maps.Clone(base.Regions)
		if out.Regions == nil {
			out.Regions = map[string][]string{}
		}
		for r, ids := range block.Regions {
			out.Regions[r] = slices.Clone(ids)
		}
	}
	if len(base.Widgets) > 0 || len(block.Widgets) > 0 {
		out.Widgets = maps.Clone(base.Widgets)
		if out.Widgets == nil {
			out.Widgets = map[string]WidgetPrefs{}
		}
		maps.Copy(out.Widgets, block.Widgets)
	}
	return out
}

// compileMerged turns one merged layout into the applied snapshot: unknown
// sections drop, unlisted sections keep template order, the hide denylist is
// enforced again (Validate already refuses it; compile stays safe for skins
// that were never validated) and widget prefs are filtered to widgets the
// registry knows with allowed chart kinds.
func compileMerged(l Layout) LayoutSnapshot {
	snap := LayoutSnapshot{
		V:         SnapshotLayoutVersion,
		Layout:    SnapshotMain{V: SnapshotLayoutVersion},
		Collapsed: map[string]bool{},
		Hidden:    map[string]bool{},
	}
	order := make([]string, 0, len(l.Order))
	seen := map[string]bool{}
	for _, id := range l.Order {
		if !knownSection(id) || seen[id] {
			continue
		}
		seen[id] = true
		order = append(order, aliasSection(id))
	}
	for _, id := range SectionTemplate {
		if seen[id] {
			continue
		}
		seen[id] = true
		// With only:true the sections a skin lists are the ones that show;
		// everything else stays in template order for the viewer's own
		// tweaks but is hidden below.
		if !l.Only {
			order = append(order, id)
		}
	}
	snap.Layout.Main = order
	for _, id := range l.Collapse {
		if knownSection(id) {
			snap.Collapsed[aliasSection(id)] = true
		}
	}
	for _, id := range l.Hide {
		if !knownSection(id) || slices.Contains(hideDenylist, aliasSection(id)) || slices.Contains(alwaysVisible, id) {
			continue
		}
		snap.Hidden[aliasSection(id)] = true
	}
	if l.Only {
		// only:true hides every section the order does not list; the
		// denylist still wins.
		for _, id := range SectionTemplate {
			if !slices.Contains(order, id) && !slices.Contains(hideDenylist, id) {
				snap.Hidden[id] = true
			}
		}
	}
	for id, span := range l.Spans {
		if knownSection(id) && slices.Contains(spans, span) {
			if snap.Spans == nil {
				snap.Spans = map[string]string{}
			}
			snap.Spans[aliasSection(id)] = span
		}
	}
	for region, ids := range l.Regions {
		if !slices.Contains(regions, region) {
			continue
		}
		kept := make([]string, 0, len(ids))
		for _, id := range ids {
			if knownSection(id) {
				kept = append(kept, aliasSection(id))
			}
		}
		if len(kept) > 0 {
			if snap.Regions == nil {
				snap.Regions = map[string][]string{}
			}
			snap.Regions[region] = kept
		}
	}
	for id, prefs := range l.Widgets {
		if prefs.Chart == "" || !WidgetChartAllowed(id, prefs.Chart) {
			continue
		}
		if snap.Widgets == nil {
			snap.Widgets = map[string]WidgetPrefs{}
		}
		snap.Widgets[id] = prefs
	}
	return snap
}

// aliasSection applies the dashboard's section id aliases
// (dashboardAliasSectionId in static-src/js/layout.js) so a skin written
// against an older section name still compiles to the live one.
func aliasSection(id string) string {
	switch id {
	case "review-pipeline-section":
		return "review-queue-section"
	case "inception-section":
		return "sessions-section"
	}
	return id
}
