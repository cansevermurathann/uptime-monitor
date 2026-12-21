package main

import "net/http"

const maxRedirectsLimit = 10

// Client responses link the request that obtained each response to the redirect
// response that created that request. Count only completed, followed hops.
// Do not expose redirect destinations or invent zero for incomplete fixtures.
func observedRedirectCount(response *http.Response) *int {
	if response == nil || response.Request == nil {
		return nil
	}
	request := response.Request
	count := 0
	for request.Response != nil {
		previous := request.Response
		if previous.Request == nil || count == maxRedirectsLimit {
			return nil
		}
		switch previous.StatusCode {
		case 301, 302, 303, 307, 308:
		default:
			return nil
		}
		count++
		request = previous.Request
	}
	return &count
}
