package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Deliberately use only the common JUnit subset. No response bodies, raw errors,
// headers, or expected assertion values are copied into the report.
type junitReport struct {
	XMLName xml.Name   `xml:"testsuites"`
	Time    string     `xml:"time,attr"`
	Suite   junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Errors   int         `xml:"errors,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Time     string      `xml:"time,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	ClassName string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
}

type junitFailure struct {
	Type    string `xml:"type,attr"`
	Message string `xml:"message,attr"`
	Detail  string `xml:",chardata"`
}

func writeJUnit(out io.Writer, results []CheckResult) error {
	suite := junitSuite{Name: "uptime-monitor", Tests: len(results)}
	var totalMS float64
	for index, result := range results {
		// Ordinals prevent CI consumers from discarding duplicate redacted URLs as
		// duplicate tests. Results are already in original merged input order.
		test := junitCase{ClassName: "uptime-monitor", Name: fmt.Sprintf("check %d: %s", index+1, result.URL), Time: junitSeconds(result.TotalDurationMS)}
		totalMS += result.TotalDurationMS
		if result.State != "UP" {
			suite.Failures++
			detail := fmt.Sprintf("state=%s status=%d", result.State, result.Status)
			if result.ErrorKind != "" {
				detail += " error_kind=" + result.ErrorKind
			}
			if result.JSONBodyTooLarge != nil {
				detail += fmt.Sprintf(" json_body_too_large=%t", *result.JSONBodyTooLarge)
			}
			if len(result.FailureReasons) > 0 {
				detail += " failure_reasons=" + strings.Join(result.FailureReasons, ",")
			}
			test.Failure = &junitFailure{Type: result.State, Message: result.State, Detail: detail}
		}
		suite.Cases = append(suite.Cases, test)
	}
	suite.Time = junitSeconds(totalMS)
	if _, err := io.WriteString(out, xml.Header); err != nil {
		return err
	}
	encoder := xml.NewEncoder(out)
	encoder.Indent("", "  ")
	return encoder.Encode(junitReport{Time: suite.Time, Suite: suite})
}

// Sum of per-check total durations, including body assertions but excluding
// worker queueing. With parallel checks this can exceed elapsed batch time.
func junitSeconds(milliseconds float64) string {
	return strconv.FormatFloat(milliseconds/1000, 'f', 6, 64)
}
