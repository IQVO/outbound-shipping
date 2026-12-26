package main

import (
	"errors"
	"regexp"
	"strconv"
)

// shipperConfig is the SSCC configuration (ADR 0019).
type shipperConfig struct {
	// GS1CompanyPrefix has NO default: empty means SSCC assignment answers
	// 409 sscc-prefix-not-configured.
	GS1CompanyPrefix   string
	SSCCExtensionDigit int
	SSCCCloseGate      bool
}

var companyPrefixRx = regexp.MustCompile(`^[0-9]{7,10}$`)

func loadShipperConfig(getenv func(string) string) (shipperConfig, []error) {
	var problems []error
	c := shipperConfig{GS1CompanyPrefix: getenv("SHIPPER_GS1_COMPANY_PREFIX"), SSCCExtensionDigit: 1}
	if c.GS1CompanyPrefix != "" && !companyPrefixRx.MatchString(c.GS1CompanyPrefix) {
		problems = append(problems, errors.New("SHIPPER_GS1_COMPANY_PREFIX must be 7 to 10 digits"))
	}
	if v := getenv("SHIPPER_SSCC_EXTENSION_DIGIT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || len(v) != 1 || n < 1 {
			problems = append(problems, errors.New("SHIPPER_SSCC_EXTENSION_DIGIT must be 1 to 9 (0 is receiving's digit)"))
		}
		c.SSCCExtensionDigit = n
	}
	switch v := getenv("SSCC_CLOSE_GATE"); v {
	case "", "off":
	case "on":
		c.SSCCCloseGate = true
	default:
		problems = append(problems, errors.New("SSCC_CLOSE_GATE must be off or on"))
	}
	return c, problems
}
