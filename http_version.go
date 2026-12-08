package main

import (
	"fmt"
	"io"
	"net/http"
)

func validHTTPVersionExpectation(version string) bool {
	return version == "" || version == "1.0" || version == "1.1" || version == "2.0"
}

// Use parsed protocol numbers, never a server-supplied label or header value.
func observedHTTPVersion(response *http.Response) string {
	switch {
	case response.ProtoMajor == 1 && response.ProtoMinor == 0:
		return "HTTP/1.0"
	case response.ProtoMajor == 1 && response.ProtoMinor == 1:
		return "HTTP/1.1"
	case response.ProtoMajor == 2 && response.ProtoMinor == 0:
		return "HTTP/2.0"
	default:
		return ""
	}
}

func writeHTTPVersionInfo(out io.Writer, results []CheckResult) error {
	if _, err := fmt.Fprint(out, "# HELP uptime_monitor_http_version_info Observed final response HTTP protocol; absent when no version was observed.\n# TYPE uptime_monitor_http_version_info gauge\n"); err != nil {
		return err
	}
	for i, result := range results {
		if result.HTTPVersion == "" {
			continue
		}
		if _, err := fmt.Fprintf(out, "uptime_monitor_http_version_info{target=\"%s\",check_index=\"%d\",version=\"%s\"} 1\n", escapeMetricLabel(result.URL), i+1, escapeMetricLabel(result.HTTPVersion)); err != nil {
			return err
		}
	}
	return nil
}
