package main

import (
	"fmt"
	"net/url"
	"strconv"
	"testing"
)

func FuzzTargetAuthority(f *testing.F) {
	for _, raw := range []string{
		"http://example.test:80/a%2fb?q=a%26b+c",
		"https://[2001:db8::1]:443/health",
		"http://[fe80::1%25eth0]:8080/",
		"http://example.test:65536/", "http://example.test:/", "http://::1/",
		"http://[localhost]/", "", "://", "http://example.test:999999999999999999999/",
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 8192 {
			return
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			return
		}
		before := *parsed
		uri := parsed.RequestURI()
		valid := validTargetAuthority(parsed)
		if *parsed != before || parsed.RequestURI() != uri {
			t.Fatal("authority validation mutated the URL")
		}
		if !valid {
			return
		}
		if parsed.Hostname() == "" {
			t.Fatal("accepted missing host")
		}
		if port := parsed.Port(); port != "" {
			number, err := strconv.ParseUint(port, 10, 64)
			if err != nil || number < 1 || number > 65535 {
				t.Fatal("accepted unusable port")
			}
		}
	})
}

func FuzzTargetPortRange(f *testing.F) {
	for _, port := range []uint32{0, 1, 80, 443, 65535, 65536, 99999, ^uint32(0)} {
		f.Add(port, false)
		f.Add(port, true)
	}
	f.Fuzz(func(t *testing.T, port uint32, ipv6 bool) {
		host := "example.test"
		if ipv6 {
			host = "[2001:db8::1]"
		}
		raw := fmt.Sprintf("https://%s:%d/service%%2fv1?q=a%%26b+c", host, port)
		parsed, err := url.Parse(raw)
		want := port >= 1 && port <= 65535
		if err != nil {
			if want {
				t.Fatalf("valid numeric endpoint did not parse: %v", err)
			}
			return
		}
		if got := validTargetAuthority(parsed); got != want {
			t.Fatalf("port=%d ipv6=%v valid=%v want=%v", port, ipv6, got, want)
		}
		if parsed.RequestURI() != "/service%2fv1?q=a%26b+c" {
			t.Fatal("encoded request target changed")
		}
	})
}
