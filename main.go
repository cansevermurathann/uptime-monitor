package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"
)

type CheckResult struct {
	JSONBodyTooLarge   *bool      `json:"json_body_too_large,omitempty"`
	ResponseAgeSeconds *int64     `json:"response_age_seconds,omitempty"`
	RedirectCount      *int       `json:"redirect_count,omitempty"`
	RetryAfterSeconds  *int64     `json:"retry_after_seconds,omitempty"`
	FailureReasons     []string   `json:"failure_reasons,omitempty"`
	FirstByteMS        *float64   `json:"first_byte_ms,omitempty"`
	CheckIndex         int        `json:"check_index,omitempty"`
	ConnectionReused   *bool      `json:"connection_reused,omitempty"`
	HTTPVersion        string     `json:"http_version,omitempty"`
	URL                string     `json:"url"`
	State              string     `json:"state"`
	Status             int        `json:"status"`
	DurationMS         float64    `json:"duration_ms"`
	TotalDurationMS    float64    `json:"total_duration_ms"`
	Error              string     `json:"error,omitempty"`
	ErrorKind          string     `json:"error_kind,omitempty"`
	TLSVersion         string     `json:"tls_version,omitempty"`
	TLSCipherSuite     string     `json:"tls_cipher_suite,omitempty"`
	TLSKeyExchange     string     `json:"tls_key_exchange,omitempty"`
	TLSChainExpiresAt  *time.Time `json:"tls_chain_expires_at,omitempty"`
	TLSExpiresAt       *time.Time `json:"tls_expires_at,omitempty"`
	HeadersMatch       *bool      `json:"headers_match,omitempty"`
	JSONMatches        *bool      `json:"json_matches,omitempty"`
	BodyMatches        *bool      `json:"body_matches,omitempty"`
}

func run(args []string, out, diagnostics io.Writer) int {
	return runWithInput(args, os.Stdin, out, diagnostics)
}

func runWithInput(args []string, input io.Reader, out, diagnostics io.Writer) int {
	return runWithContext(context.Background(), args, input, out, diagnostics)
}

func runWithContext(parent context.Context, args []string, input io.Reader, out, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("uptime-monitor", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	var rawHeaders []string
	flags.Func("expect-header", "require NAME:VALUE in response headers (repeatable, exact value)", func(value string) error {
		rawHeaders = append(rawHeaders, value)
		return nil
	})
	var absentHeaders []string
	flags.Func("expect-header-absent", "require NAME to be absent from the final response headers (repeatable)", func(value string) error {
		absentHeaders = append(absentHeaders, value)
		return nil
	})
	var expectedJSONPresent []string
	flags.Func("expect-json-exists", "require a JSON Pointer to exist in a GET response (repeatable; null counts as present)", func(value string) error {
		expectedJSONPresent = append(expectedJSONPresent, value)
		return nil
	})
	var expectedJSONTypes []string
	flags.Func("expect-json-type", "require JSON assertion {\"pointer\":\"/uptime_seconds\",\"type\":\"number\"} in a GET response (repeatable)", func(value string) error {
		expectedJSONTypes = append(expectedJSONTypes, value)
		return nil
	})
	var expectedJSONRaw []string
	flags.Func("expect-json", "require JSON assertion {\"pointer\":\"/status\",\"value\":\"healthy\"} in a GET response of at most 64 KiB (repeatable; all must match)", func(value string) error {
		expectedJSONRaw = append(expectedJSONRaw, value)
		return nil
	})
	expectedNoStore := flags.Bool("expect-no-store", false, "require a valueless no-store directive in final response Cache-Control")
	expectedContentType := flags.String("expect-content-type", "", "require a response media type such as application/json, ignoring valid parameters")
	expectedBody := flags.String("expect-body", "", "require a literal substring in the first 64 KiB of a GET response")
	certChainExpiry := flags.Duration("cert-chain-expiry", 0, "fail HTTPS checks when the best verified certificate chain expires within this duration (0 disables)")
	certExpiry := flags.Duration("cert-expiry", 0, "fail HTTPS checks when the leaf certificate expires within this duration (0 disables)")
	clientCert := flags.String("client-cert", "", "PEM client certificate chain for mutual TLS")
	clientKey := flags.String("client-key", "", "PEM private key matching -client-cert")
	requestHeadersFile := flags.String("request-headers", "", "JSON file of request headers; all targets must share one origin")
	minTLSVersion := flags.String("min-tls-version", "", "require HTTPS targets and minimum TLS version 1.2 or 1.3 (empty uses Go defaults)")
	caFile := flags.String("ca-file", "", "PEM certificates to trust in addition to system roots")
	deadline := flags.Duration("deadline", 0, "maximum time for the entire request phase (0 disables)")
	proxyMode := flags.String("proxy-mode", "environment", "proxy routing: environment (HTTP_PROXY, HTTPS_PROXY, NO_PROXY) or direct")
	method := flags.String("method", http.MethodGet, "HTTP request method (GET or HEAD)")
	maxRedirects := flags.Int("max-redirects", 0, "follow up to this many same-origin HTTP redirects (0-10; 0 disables)")
	httpMode := flags.String("http-mode", "auto", "HTTP negotiation: auto or http1 (disable HTTP/2 for this invocation)")
	expectedHTTPVersion := flags.String("expect-http-version", "", "require observed HTTP version 1.0, 1.1, or 2.0 (empty accepts any)")
	expectedStatus := flags.String("expect-status", "0", "accept listed final HTTP statuses, e.g. 200,204 (0 alone accepts any 2xx)")
	file := flags.String("file", "", "read one HTTP URL per line (use - for stdin)")
	maxTargets := flags.Int("max-targets", 1000, "maximum combined targets from arguments and file/stdin (1-10000)")
	workers := flags.Int("concurrency", 1, "maximum simultaneous requests (1-32)")
	summary := flags.Bool("summary", false, "write batch result counts to stderr after per-target output")
	prometheusFile := flags.String("prometheus-file", "", "publish completed Prometheus snapshots to a .prom file (no stdout)")
	prometheusOutput := flags.Bool("prometheus", false, "write Prometheus text exposition for textfile collectors")
	validateConfig := flags.Bool("validate-config", false, "validate configuration without network checks or snapshot writes; print a JSON count report")
	showVersion := flags.Bool("version", false, "print JSON build provenance and exit without checking targets")
	junitOutput := flags.Bool("junit", false, "write one JUnit XML report to stdout for CI test reporting")
	jsonOutput := flags.Bool("json", false, "write one JSON object per target")
	maxResponseAge := flags.Duration("max-response-age", 0, "require one known final Age no greater than this duration (0 disables)")
	maxHeaderBytes := flags.Int64("max-header-bytes", 64*1024, "maximum response-header bytes per target (1-16777216; default 65536)")
	maxTotalLatency := flags.Duration("max-total-latency", 0, "fail successful checks above this total check duration (0 disables)")
	maxLatency := flags.Duration("max-latency", 0, "fail successful checks above this response-header latency (0 disables)")
	timeout := flags.Duration("timeout", 5*time.Second, "maximum time per request")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		if err := writeVersion(out); err != nil {
			fmt.Fprintln(diagnostics, "write version:", err)
			return 2
		}
		return 0
	}
	if *proxyMode != "environment" && *proxyMode != "direct" {
		fmt.Fprintln(diagnostics, "proxy-mode must be environment or direct")
		return 2
	}
	if *httpMode != "auto" && *httpMode != "http1" {
		fmt.Fprintln(diagnostics, "http-mode must be auto or http1")
		return 2
	}
	if *httpMode == "http1" && *expectedHTTPVersion == "2.0" {
		fmt.Fprintln(diagnostics, "http-mode http1 cannot be combined with expect-http-version 2.0")
		return 2
	}
	if !validHTTPVersionExpectation(*expectedHTTPVersion) {
		fmt.Fprintln(diagnostics, "expect-http-version must be 1.0, 1.1, or 2.0")
		return 2
	}
	minimumTLS, err := parseMinimumTLSVersion(*minTLSVersion)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	if *maxRedirects < 0 || *maxRedirects > maxRedirectsLimit {
		fmt.Fprintln(diagnostics, "max-redirects must be from 0 to 10")
		return 2
	}
	if *junitOutput && (*jsonOutput || *prometheusOutput || *prometheusFile != "") {
		fmt.Fprintln(diagnostics, "junit cannot be combined with json, prometheus or prometheus-file")
		return 2
	}
	if *prometheusFile != "" && (*prometheusOutput || *jsonOutput) {
		fmt.Fprintln(diagnostics, "prometheus-file cannot be combined with prometheus or json")
		return 2
	}
	if *prometheusOutput && *jsonOutput {
		fmt.Fprintln(diagnostics, "prometheus and json output modes are mutually exclusive")
		return 2
	}
	if *maxResponseAge < 0 {
		fmt.Fprintln(diagnostics, "max-response-age must be non-negative")
		return 2
	}
	if *maxHeaderBytes < 1 || *maxHeaderBytes > 16*1024*1024 {
		fmt.Fprintln(diagnostics, "max-header-bytes must be from 1 to 16777216")
		return 2
	}
	expectedHeaders, err := parseHeaderExpectations(rawHeaders)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	contentTypeExpectation, err := parseContentTypeExpectation(*expectedContentType)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	if contentTypeExpectation != nil {
		expectedHeaders = append(expectedHeaders, *contentTypeExpectation)
	}
	if *expectedNoStore {
		expectedHeaders = append(expectedHeaders, headerExpectation{name: "Cache-Control", cacheNoStore: true})
	}
	absentExpectations, err := parseAbsentHeaderExpectations(absentHeaders, expectedHeaders)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	expectedHeaders = append(expectedHeaders, absentExpectations...)
	var expectedJSON jsonExpectations
	if len(expectedJSONRaw) > 0 && *method != http.MethodGet {
		fmt.Fprintln(diagnostics, "expect-json requires GET")
		return 2
	}
	if len(expectedJSONPresent) > 0 && *method != http.MethodGet {
		fmt.Fprintln(diagnostics, "expect-json-exists requires GET")
		return 2
	}
	if len(expectedJSONTypes) > 0 && *method != http.MethodGet {
		fmt.Fprintln(diagnostics, "expect-json-type requires GET")
		return 2
	}
	for _, raw := range expectedJSONTypes {
		expected, err := parseJSONTypeExpectation(raw)
		if err != nil {
			fmt.Fprintln(diagnostics, err)
			return 2
		}
		expectedJSON = append(expectedJSON, expected)
	}
	for _, raw := range expectedJSONRaw {
		expected, err := parseJSONExpectation(raw)
		if err != nil {
			fmt.Fprintln(diagnostics, err)
			return 2
		}
		expectedJSON = append(expectedJSON, expected)
	}
	for _, pointer := range expectedJSONPresent {
		expected, err := parseJSONPresence(pointer)
		if err != nil {
			fmt.Fprintln(diagnostics, err)
			return 2
		}
		expectedJSON = append(expectedJSON, expected)
	}
	if err := validateJSONExpectations(expectedJSON); err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	if *expectedBody != "" && (*method != http.MethodGet || len(*expectedBody) > 64*1024) {
		fmt.Fprintln(diagnostics, "expect-body requires GET and a substring of at most 64 KiB")
		return 2
	}
	if *certChainExpiry < 0 {
		fmt.Fprintln(diagnostics, "cert-chain-expiry must be non-negative")
		return 2
	}
	if *certExpiry < 0 {
		fmt.Fprintln(diagnostics, "cert-expiry must be non-negative")
		return 2
	}
	if *deadline < 0 {
		fmt.Fprintln(diagnostics, "deadline must be non-negative")
		return 2
	}
	if *method != http.MethodGet && *method != http.MethodHead {
		fmt.Fprintln(diagnostics, "method must be GET or HEAD")
		return 2
	}
	expectedStatuses, err := parseStatusExpectation(*expectedStatus)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}

	if *maxTargets < 1 || *maxTargets > 10000 {
		fmt.Fprintln(diagnostics, "max-targets must be from 1 to 10000")
		return 2
	}
	targets := flags.Args()
	if len(targets) > *maxTargets {
		fmt.Fprintln(diagnostics, "combined target count exceeds max-targets")
		return 2
	}
	if *file != "" {
		var loaded []string
		var err error
		if *file == "-" {
			loaded, err = readTargets(input, *maxTargets-len(targets))
		} else {
			loaded, err = loadTargets(*file, *maxTargets-len(targets))
		}
		if err != nil {
			fmt.Fprintln(diagnostics, "read targets:", err)
			return 2
		}
		targets = append(loaded, targets...)
	}
	if len(targets) == 0 || *timeout <= 0 || *workers < 1 || *workers > 32 || *maxLatency < 0 || *maxTotalLatency < 0 {
		fmt.Fprintln(diagnostics, "provide HTTP URLs, a positive -timeout, -concurrency from 1 to 32, and non-negative -max-latency and -max-total-latency")
		return 2
	}
	for index, target := range targets {
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			fmt.Fprintf(diagnostics, "target %d: each target must be an HTTP(S) URL without credentials\n", index+1)
			return 2
		}
		if !validTargetAuthority(u) {
			fmt.Fprintf(diagnostics, "target %d: each target must have a valid host and a port from 1 to 65535; IPv6 literals require brackets\n", index+1)
			return 2
		}
		if minimumTLS != 0 && u.Scheme != "https" {
			fmt.Fprintf(diagnostics, "target %d: min-tls-version requires HTTPS targets\n", index+1)
			return 2
		}
	}
	var requestHeaders http.Header
	var headerOrigin *url.URL
	if *requestHeadersFile != "" {
		requestHeaders, err = loadRequestHeaders(*requestHeadersFile)
		if err != nil {
			fmt.Fprintln(diagnostics, err)
			return 2
		}
		headerOrigin, _ = url.Parse(targets[0])
		for index, target := range targets {
			u, _ := url.Parse(target)
			if !sameOrigin(headerOrigin, u) {
				fmt.Fprintf(diagnostics, "target %d: request-headers requires all targets to share one origin (scheme, host, and port)\n", index+1)
				return 2
			}
		}
	}
	transport, err := newTransport(*caFile, *clientCert, *clientKey)
	if err != nil {
		fmt.Fprintln(diagnostics, "configure TLS:", err)
		return 2
	}
	// Change only the invocation-owned clone, before any concurrent requests.
	if *proxyMode == "direct" {
		transport.Proxy = nil
	}
	// Restrict only the invocation-owned transport, before workers start.
	if *httpMode == "http1" {
		transport.Protocols = new(http.Protocols)
		transport.Protocols.SetHTTP1(true)
	}
	setMinimumTLSVersion(transport, minimumTLS)
	// Set the limit on this invocation's transport before starting any workers.
	transport.MaxResponseHeaderBytes = *maxHeaderBytes
	if *validateConfig {
		defer transport.CloseIdleConnections()
		if *prometheusFile != "" {
			if err := validateMetricSnapshotPath(*prometheusFile); err != nil {
				fmt.Fprintln(diagnostics, "prepare prometheus-file failed")
				return 2
			}
		}
		if err := writeConfigurationValidation(out, len(targets)); err != nil {
			fmt.Fprintln(diagnostics, "write validation:", err)
			return 2
		}
		return 0
	}
	var requestTransport http.RoundTripper = transport
	if requestHeaders != nil {
		requestTransport = &requestHeaderTransport{base: transport, headers: requestHeaders, origin: headerOrigin}
	}
	client := &http.Client{Transport: requestTransport, Timeout: *timeout, CheckRedirect: redirectPolicy(*maxRedirects)}
	defer client.CloseIdleConnections()
	var snapshot *metricSnapshot
	if *prometheusFile != "" {
		snapshot, err = newMetricSnapshot(*prometheusFile)
		if err != nil {
			fmt.Fprintln(diagnostics, "prepare prometheus-file failed")
			return 2
		}
		defer snapshot.cleanup()
	}
	ctx, stop := signal.NotifyContext(parent, shutdownSignals()...)
	defer stop()
	if *deadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *deadline)
		defer cancel()
	}
	policy := checkPolicy{
		expectedHTTPVersion: *expectedHTTPVersion,
		expectedStatuses:    expectedStatuses,
		maxResponseAge:      *maxResponseAge,
		maxLatency:          *maxLatency,
		maxTotalLatency:     *maxTotalLatency,
		certExpiry:          *certExpiry,
		certChainExpiry:     *certChainExpiry,
	}
	results := make([]CheckResult, len(targets))
	jobs := make(chan int)
	var group sync.WaitGroup
	for worker := 0; worker < min(*workers, len(targets)); worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range jobs {
				result := check(ctx, client, targets[index], *method, *expectedBody, expectedHeaders, expectedJSON)
				result.CheckIndex = index + 1
				results[index] = policy.apply(result, time.Now())
			}
		}()
	}
	for index := range targets {
		jobs <- index
	}
	close(jobs)
	group.Wait()
	completedAt := time.Now()
	if *prometheusOutput {
		if err := writePrometheus(out, results, completedAt); err != nil {
			fmt.Fprintln(diagnostics, "write results:", err)
			return 2
		}
	}
	if *junitOutput {
		if err := writeJUnit(out, results); err != nil {
			fmt.Fprintln(diagnostics, "write results:", err)
			return 2
		}
	}
	var resultEncoder *json.Encoder
	if *jsonOutput {
		resultEncoder = json.NewEncoder(out)
	}
	exitCode := 0
	for _, result := range results {
		if result.State != "UP" {
			exitCode = 1
		}
		if *prometheusOutput || snapshot != nil || *junitOutput {
			continue
		}
		var outputErr error
		if resultEncoder != nil {
			outputErr = resultEncoder.Encode(result)
		} else {
			outputErr = writeTextResult(out, result)
		}
		if outputErr != nil {
			fmt.Fprintln(diagnostics, "write results:", outputErr)
			return 2
		}
	}
	if *summary {
		if err := writeSummary(diagnostics, results); err != nil {
			return 2
		}
	}
	if snapshot != nil && ctx.Err() == nil {
		if err := snapshot.publish(ctx, func(out io.Writer) error {
			return writePrometheus(out, results, completedAt)
		}); err != nil {
			if ctx.Err() == nil {
				fmt.Fprintln(diagnostics, "publish prometheus-file failed")
				return 2
			}
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return 130
	}
	if snapshot != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 1
	}
	return exitCode
}

// Each invocation owns its transport and its additional trust roots.
func newTransport(caFile, clientCertFile, clientKeyFile string) (*http.Transport, error) {
	if (clientCertFile == "") != (clientKeyFile == "") {
		return nil, errors.New("client-cert and client-key must be supplied together")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile == "" && clientCertFile == "" {
		return transport, nil
	}
	config := &tls.Config{}
	if caFile != "" {
		data, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("load system roots: %w", err)
		}
		if !roots.AppendCertsFromPEM(data) {
			return nil, errors.New("CA file must contain at least one PEM certificate")
		}
		config.RootCAs = roots
	}
	if clientCertFile != "" {
		certificate, err := tls.LoadX509KeyPair(clientCertFile, clientKeyFile)
		if err != nil {
			return nil, fmt.Errorf("load client certificate/key pair: %w", err)
		}
		config.Certificates = []tls.Certificate{certificate}
	}
	transport.TLSClientConfig = config
	return transport, nil
}

func loadTargets(path string, remaining int) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readTargets(file, remaining)
}

// Bound the complete inventory, including blank and comment lines. Read one
// extra byte to distinguish an exact-size file from a truncated valid prefix.
const maxTargetInventoryBytes = 8 * 1024 * 1024

// Stop on the first excess target rather than loading an unbounded list. A
// scanner can read ahead by its bounded buffer; comments do not consume slots.
func readTargets(input io.Reader, remaining int) ([]string, error) {
	if remaining < 0 {
		return nil, errors.New("target list exceeds remaining max-targets budget")
	}
	var targets []string
	bounded := &io.LimitedReader{R: input, N: maxTargetInventoryBytes + 1}
	scanner := bufio.NewScanner(bounded)
	firstLine := true
	for scanner.Scan() {
		if bounded.N == 0 {
			return nil, errors.New("target inventory exceeds 8 MiB")
		}
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\uFEFF")
			firstLine = false
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(targets) == remaining {
			return nil, errors.New("target list exceeds remaining max-targets budget")
		}
		targets = append(targets, line)
	}
	if bounded.N == 0 {
		return nil, errors.New("target inventory exceeds 8 MiB")
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return targets, nil
}

func check(ctx context.Context, client *http.Client, target, method, expectedBody string, expectedHeaders []headerExpectation, expectedJSON jsonExpectations) (result CheckResult) {
	started := time.Now()
	defer func() {
		result.TotalDurationMS = float64(time.Since(started)) / float64(time.Millisecond)
	}()
	connection := &connectionObservation{}
	firstByte := &firstByteObservation{}
	tracedContext := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: connection.gotConn, GotFirstResponseByte: func() { firstByte.observe(time.Since(started)) }})
	request, err := http.NewRequestWithContext(tracedContext, method, target, nil)
	var response *http.Response
	if err == nil {
		response, err = client.Do(request)
	}
	elapsed := time.Since(started)

	displayURL, _ := url.Parse(target)
	displayURL.RawQuery = ""
	displayURL.ForceQuery = false
	displayURL.Fragment = ""
	displayURL.RawFragment = ""
	result = CheckResult{URL: displayURL.String(), State: "UP", DurationMS: float64(elapsed) / float64(time.Millisecond), ConnectionReused: connection.snapshot(), FirstByteMS: firstByte.snapshot(elapsed)}
	if err != nil {
		result.State = "DOWN"
		result.Error = "request failed"
		result.ErrorKind = requestErrorKind(ctx, err)
		if result.ErrorKind == "timeout" || result.ErrorKind == "batch_deadline" {
			result.Error = "request timed out"
		} else if result.ErrorKind == "canceled" {
			result.Error = "request canceled"
		}
	} else {
		result.ResponseAgeSeconds = responseAge(response)
		result.RedirectCount = observedRedirectCount(response)
		result.HTTPVersion = observedHTTPVersion(response)
		result.Status = response.StatusCode
		result.RetryAfterSeconds = responseRetryAfter(response, time.Now())
		if len(expectedHeaders) > 0 {
			matches := headersMatch(response.Header, expectedHeaders)
			result.HeadersMatch = &matches
		}
		if response.TLS != nil && len(response.TLS.PeerCertificates) > 0 {
			expires := response.TLS.PeerCertificates[0].NotAfter.UTC()
			result.TLSExpiresAt = &expires
		}
		// Publish negotiation details only after certificate-chain verification.
		if response.TLS != nil && len(response.TLS.VerifiedChains) > 0 {
			result.TLSChainExpiresAt = verifiedChainExpiry(response.TLS.VerifiedChains)
			result.TLSVersion = tls.VersionName(response.TLS.Version)
			result.TLSCipherSuite = tls.CipherSuiteName(response.TLS.CipherSuite)
			result.TLSKeyExchange = observedTLSKeyExchange(response.TLS)
		}
		defer response.Body.Close()
		if expectedBody != "" || len(expectedJSON) > 0 {
			limit := int64(jsonBodyLimit)
			if len(expectedJSON) > 0 {
				limit++
			}
			body, readErr := readAssertionBody(response, limit)
			if readErr != nil {
				result.State = "DOWN"
				result.Error = "response body read failed"
				result.ErrorKind = requestErrorKind(ctx, readErr)
				if result.ErrorKind == "timeout" || result.ErrorKind == "batch_deadline" {
					result.Error = "response body read timed out"
				} else if result.ErrorKind == "canceled" {
					result.Error = "response body read canceled"
				}
				return result
			}
			if expectedBody != "" {
				matches := strings.Contains(string(body[:min(len(body), jsonBodyLimit)]), expectedBody)
				result.BodyMatches = &matches
			}
			if len(expectedJSON) > 0 {
				// The existing JSON read already includes one overflow byte.
				tooLarge := len(body) > jsonBodyLimit
				result.JSONBodyTooLarge = &tooLarge
				matches := expectedJSON.matches(body)
				result.JSONMatches = &matches
			}
		}
	}

	return result
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
