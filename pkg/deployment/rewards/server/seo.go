// Package rewardsserver pkg/deployment/rewards/server/seo.go c3-app-rewards
//
// Per-page SEO metadata and JSON-LD built from hist/<date>_stats.txt, the file the page is
// rendered from, so metadata cannot diverge from content.
package rewardsserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// rewardStats is the parsed summary of a _stats.txt for SEO meta. A zero field could not
// be parsed, and callers fall back to a generic description.
type rewardStats struct {
	Date             string  // YYYY-MM-DD (from "date:" line)
	QualifyingVisors int     // from "qualifying visors:" (first occurrence — Presence Pool)
	IneligibleVisors int     // number of rows in hist/<date>_ineligible.csv
	TotalRewardSKY   float64 // from "Total Reward Amount (both pools):" (or single-pool variant)
	UniqueIPs        int     // from "Unique IP Addresses:"
	Countries        int     // distinct country codes in the Regional Saturation table
	TotalBandwidth   string  // from "total network bandwidth:" (already human-readable)
	RewardMode       string  // from "reward mode:" (e.g. "presence + bandwidth")
}

// parseRewardStats reads hist/<date>_stats.txt. A missing or malformed file gives an
// empty struct, which the methods handle.
func parseRewardStats(wd, date string) rewardStats {
	stats := rewardStats{Date: date}
	path := filepath.Join(wd, "hist", date+"_stats.txt")
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return stats
	}
	body := string(data)

	// Use the first match, as qualifying visors repeats per pool with the same count. The
	// regex groups guarantee parsing, so strconv errors are ignored.
	if m := regexp.MustCompile(`(?m)^qualifying visors:\s*(\d+)`).FindStringSubmatch(body); len(m) == 2 {
		stats.QualifyingVisors, _ = strconv.Atoi(m[1]) //nolint:errcheck
	}
	if m := regexp.MustCompile(`(?m)^Total Reward Amount.*:\s*([0-9]+\.[0-9]+)`).FindStringSubmatch(body); len(m) == 2 {
		stats.TotalRewardSKY, _ = strconv.ParseFloat(m[1], 64) //nolint:errcheck
	}
	if m := regexp.MustCompile(`(?m)^Unique IP Addresses:\s*(\d+)`).FindStringSubmatch(body); len(m) == 2 {
		stats.UniqueIPs, _ = strconv.Atoi(m[1]) //nolint:errcheck
	}
	if m := regexp.MustCompile(`(?m)^total network bandwidth:\s*(.+)$`).FindStringSubmatch(body); len(m) == 2 {
		stats.TotalBandwidth = strings.TrimSpace(m[1])
	}
	if m := regexp.MustCompile(`(?m)^reward mode:\s*(.+)$`).FindStringSubmatch(body); len(m) == 2 {
		stats.RewardMode = strings.TrimSpace(m[1])
	}

	// Count the Regional Saturation data rows. Stop at a blank line or "Total Reward Amount"
	// so tail content is not counted.
	if i := strings.Index(body, "CC    Visors"); i >= 0 {
		tail := body[i:]
		// Drop the header line itself.
		if nl := strings.Index(tail, "\n"); nl >= 0 {
			tail = tail[nl+1:]
		}
		ccLine := regexp.MustCompile(`^[A-Z]{2}\s+\d+`)
		for line := range strings.SplitSeq(tail, "\n") {
			line = strings.TrimRight(line, "\r")
			if line == "" || strings.HasPrefix(line, "Total Reward Amount") {
				break
			}
			if ccLine.MatchString(line) {
				stats.Countries++
			}
		}
	}

	// The ineligible count is the CSV's rows. Old dates have no file, which means 0.
	if ineligibleData, err := os.ReadFile(filepath.Join(wd, "hist", date+"_ineligible.csv")); err == nil { //nolint:gosec
		// Count non-empty lines.
		for line := range strings.SplitSeq(string(ineligibleData), "\n") {
			if strings.TrimSpace(line) != "" {
				stats.IneligibleVisors++
			}
		}
	}

	return stats
}

// title returns the per-date page title prefix. htmlHeadTemplate appends the site name.
func (s rewardStats) title(date string) string {
	if s.QualifyingVisors == 0 || s.TotalRewardSKY == 0 {
		return "Skycoin Rewards " + date
	}
	// Show "X of Y (Z ineligible)" when recorded so excluded visors are not hidden.
	if s.IneligibleVisors > 0 {
		return fmt.Sprintf("Skycoin Rewards %s — %.2f SKY to %d of %d visors (%d ineligible)",
			date, s.TotalRewardSKY, s.QualifyingVisors,
			s.QualifyingVisors+s.IneligibleVisors, s.IneligibleVisors)
	}
	return fmt.Sprintf("Skycoin Rewards %s — %.2f SKY to %d visors", date, s.TotalRewardSKY, s.QualifyingVisors)
}

// description returns a per-page description with real visor count, SKY and countries.
func (s rewardStats) description(date string) string {
	// If stats did not parse, use a generic stub instead of an empty-looking description.
	if s.QualifyingVisors == 0 || s.TotalRewardSKY == 0 {
		return "Skycoin reward calculation details for " + date + " on the Skywire Network."
	}
	parts := []string{
		fmt.Sprintf("On %s the Skywire Network distributed %.6f SKY to %d qualifying visors", date, s.TotalRewardSKY, s.QualifyingVisors),
	}
	if s.Countries > 0 {
		parts = append(parts, fmt.Sprintf("across %d countries", s.Countries))
	}
	if s.UniqueIPs > 0 {
		parts = append(parts, fmt.Sprintf("from %d unique IPs", s.UniqueIPs))
	}
	desc := strings.Join(parts, " ") + "."
	if s.TotalBandwidth != "" {
		desc += fmt.Sprintf(" Bandwidth pool aggregate: %s.", s.TotalBandwidth)
	}
	return desc
}

// jsonLD returns the schema.org Dataset block in its <script> tag for this date.
// It is empty if stats did not parse, and the template then emits nothing.
func (s rewardStats) jsonLD(canonicalURL, date string) string {
	if s.QualifyingVisors == 0 || s.TotalRewardSKY == 0 || canonicalURL == "" {
		return ""
	}
	// Derive the index URL from canonical so isPartOf uses whatever host --canonical sets.
	idx := canonicalURL
	if i := strings.Index(canonicalURL, "/skycoin-rewards/"); i >= 0 {
		idx = canonicalURL[:i+len("/skycoin-rewards")]
	}

	type propVal struct {
		Type     string `json:"@type"`
		Name     string `json:"name"`
		Value    any    `json:"value"`
		UnitText string `json:"unitText,omitempty"`
	}
	type dataDl struct {
		Type           string `json:"@type"`
		EncodingFormat string `json:"encodingFormat"`
		Name           string `json:"name"`
		ContentURL     string `json:"contentUrl"`
	}
	type partOf struct {
		Type string `json:"@type"`
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	type creator struct {
		Type string `json:"@type"`
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	doc := map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Dataset",
		"name":        fmt.Sprintf("Skycoin Rewards %s", date),
		"description": s.description(date),
		"url":         canonicalURL,
		"isPartOf": partOf{
			Type: "Dataset",
			Name: "Skywire Network Daily Reward Distributions",
			URL:  idx,
		},
		"creator": creator{
			Type: "Organization",
			Name: "Skywire",
			URL:  "https://github.com/skycoin/skywire",
		},
		"dateCreated": date,
		"license":     "https://github.com/skycoin/skywire/blob/develop/LICENSE",
		"variableMeasured": []propVal{
			{Type: "PropertyValue", Name: "qualifying visors", Value: s.QualifyingVisors},
			{Type: "PropertyValue", Name: "total SKY distributed", Value: s.TotalRewardSKY, UnitText: "SKY"},
			{Type: "PropertyValue", Name: "unique IP addresses", Value: s.UniqueIPs},
			{Type: "PropertyValue", Name: "countries represented", Value: s.Countries},
		},
		"distribution": []dataDl{
			{Type: "DataDownload", EncodingFormat: "text/csv", Name: "reward transactions (broadcast input)", ContentURL: canonicalURL + "_rewardtxn0.csv"},
			{Type: "DataDownload", EncodingFormat: "text/csv", Name: "per-visor shares + reward breakdown", ContentURL: canonicalURL + "_shares.csv"},
			{Type: "DataDownload", EncodingFormat: "text/csv", Name: "ineligibility audit", ContentURL: canonicalURL + "_ineligible.csv"},
			{Type: "DataDownload", EncodingFormat: "text/plain", Name: "statistical summary", ContentURL: canonicalURL + "_stats.txt"},
		},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	return `<script type='application/ld+json'>` + string(b) + `</script>`
}
