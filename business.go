package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Business is one owner-configured client profile that bids are
// matched against. No business is ever invented: the server ships
// with the agency's own profile as the default, and any other
// business comes from data/businesses.json, which the owner edits.
// Entries marked sample:true in that file are never loaded as real.
type Business struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Services            []string          `json:"services"`
	NAICS               []string          `json:"naics"`
	LaGovCategories     map[string]string `json:"lagovCategories"`
	EmployeesFullTime   int               `json:"employeesFullTime"`
	MiddlemanOnly       bool              `json:"middlemanOnly"`
	NoContractorLicence bool              `json:"noContractorLicence"`
	ZeroCapitalOnly     bool              `json:"zeroCapitalOnly"`
	PreferMinUSD        int               `json:"preferMinUSD"`
	PreferMaxUSD        int               `json:"preferMaxUSD"`
	MaxUSD              int               `json:"maxUSD"`
	Sample              bool              `json:"sample,omitempty"`
}

// DefaultBusiness is the agency's own profile: Copper Consulting
// Agency, Baton Rouge, LA — Professional/Scientific/Technical
// Services, NAICS 541990, LaGov categories Computer Services
// 81110000, IT Service Delivery 81160000, Management Advisory
// Services 80100000, Software 43230000; 1 full-time employee;
// prime-and-sub middleman only; no contractor licence held;
// zero-capital entry only; prefers small purchases, especially
// $25,000–$30,000, up to $60,000.
func DefaultBusiness() Business {
	return Business{
		ID:       "copper-consulting-agency",
		Name:     "Copper Consulting Agency",
		Services: []string{"Professional, Scientific and Technical Services"},
		NAICS:    []string{"541990"},
		LaGovCategories: map[string]string{
			"81110000": "Computer Services",
			"81160000": "IT Service Delivery",
			"80100000": "Management Advisory Services",
			"43230000": "Software",
		},
		EmployeesFullTime:   1,
		MiddlemanOnly:       true,
		NoContractorLicence: true,
		ZeroCapitalOnly:     true,
		PreferMinUSD:        25000,
		PreferMaxUSD:        30000,
		MaxUSD:              60000,
	}
}

// LoadBusinesses reads path when it exists and returns its non-sample
// entries (sample entries are skipped, never loaded as real). When the
// file is absent it returns just the default business. Unknown JSON
// fields are an error — a typo in a business file must not silently
// do nothing.
func LoadBusinesses(path string) ([]Business, error) {
	def := DefaultBusiness()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Business{def}, nil
		}
		return nil, fmt.Errorf("read businesses %s: %w", path, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var list []Business
	if err := dec.Decode(&list); err != nil {
		return nil, fmt.Errorf("parse businesses %s: %w", path, err)
	}
	out := []Business{}
	seen := map[string]bool{}
	for _, b := range list {
		if b.Sample {
			continue // clearly labeled SAMPLE — never loaded as real
		}
		if strings.TrimSpace(b.ID) == "" || strings.TrimSpace(b.Name) == "" {
			return nil, fmt.Errorf("businesses %s: entry with empty id or name", path)
		}
		if seen[b.ID] {
			return nil, fmt.Errorf("businesses %s: duplicate id %q", path, b.ID)
		}
		seen[b.ID] = true
		out = append(out, b)
	}
	if len(out) == 0 {
		return []Business{def}, nil
	}
	return out, nil
}
