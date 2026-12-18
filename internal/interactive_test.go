package internal

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const testBaseUrl = "http://example.com"
const testCmd = "helpdesk-k8s"

// Regression tests for PR #61 review comments: handlerToken must classify tokenBytes by route
// (otpCallbackPath vs. the legacy "/" route), not by HTTP method — a GET and a POST to the same
// route must parse identically.

func TestHandlerToken_PostLegacyRoute_RawToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("raw-opaque-token-value"))
	req.Header.Set("Origin", testBaseUrl)
	res := httptest.NewRecorder()

	completed, result := handlerToken(testBaseUrl, testCmd, 12345, false, res, req)

	if !completed {
		t.Fatal("expected completed=true")
	}
	if result.err != nil {
		t.Fatalf("expected no error for a plain legacy token body, got %v", result.err)
	}
	if result.Token != "raw-opaque-token-value" {
		t.Fatalf("expected raw token to pass through verbatim, got %q", result.Token)
	}
	if result.OTP != "" {
		t.Fatalf("expected no OTP on the legacy route, got %q", result.OTP)
	}
}

func TestHandlerToken_PostLegacyRoute_EmptyBodyIsCanceled(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
	req.Header.Set("Origin", testBaseUrl)
	res := httptest.NewRecorder()

	completed, result := handlerToken(testBaseUrl, testCmd, 12345, false, res, req)

	if !completed {
		t.Fatal("expected completed=true")
	}
	if result.err == nil || result.err.Error() != "canceled" {
		t.Fatalf("expected a canceled error for an empty legacy POST body, got %v", result.err)
	}
}

func TestHandlerToken_PostOtpRoute_JSONWithOTP(t *testing.T) {
	body := `{"token":"abc-token","otp":"123456"}`
	req := httptest.NewRequest(http.MethodPost, otpCallbackPath, strings.NewReader(body))
	req.Header.Set("Origin", testBaseUrl)
	res := httptest.NewRecorder()

	completed, result := handlerToken(testBaseUrl, testCmd, 12345, true, res, req)

	if !completed {
		t.Fatal("expected completed=true")
	}
	if result.err != nil {
		t.Fatalf("expected no error, got %v", result.err)
	}
	if result.Token != "abc-token" || result.OTP != "123456" {
		t.Fatalf("expected token+otp parsed from JSON, got Token=%q OTP=%q", result.Token, result.OTP)
	}
}

func TestHandlerToken_GetOtpRoute_JSONWithOTP(t *testing.T) {
	payload := `{"token":"abc-token","otp":"123456"}`
	target := otpCallbackPath + "?t=" + url.QueryEscape(payload)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	res := httptest.NewRecorder()

	completed, result := handlerToken(testBaseUrl, testCmd, 12345, true, res, req)

	if !completed {
		t.Fatal("expected completed=true")
	}
	if result.err != nil {
		t.Fatalf("expected no error, got %v", result.err)
	}
	if result.Token != "abc-token" || result.OTP != "123456" {
		t.Fatalf("expected a GET to the OTP route to parse token+otp from the JSON query payload, got Token=%q OTP=%q", result.Token, result.OTP)
	}
}

func TestHandlerToken_GetLegacyRoute_RawToken(t *testing.T) {
	target := "/?t=" + url.QueryEscape("raw-opaque-token-value")
	req := httptest.NewRequest(http.MethodGet, target, nil)
	res := httptest.NewRecorder()

	completed, result := handlerToken(testBaseUrl, testCmd, 12345, false, res, req)

	if !completed {
		t.Fatal("expected completed=true")
	}
	if result.err != nil {
		t.Fatalf("expected no error, got %v", result.err)
	}
	if result.Token != "raw-opaque-token-value" {
		t.Fatalf("expected raw token to pass through verbatim, got %q", result.Token)
	}
}

func TestHandlerToken_GetCanceled(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/?canceled=true", nil)
	res := httptest.NewRecorder()

	completed, result := handlerToken(testBaseUrl, testCmd, 12345, false, res, req)

	if !completed {
		t.Fatal("expected completed=true")
	}
	if result.err == nil || result.err.Error() != "canceled" {
		t.Fatalf("expected a canceled error, got %v", result.err)
	}
}

// Regression test for a PR #61 review comment: the cancel/success redirect must reflect the
// actual calling app (helpdesk-k8s, duplo-aws-credential-process, ...), not a hardcoded
// "duplo-jit" — it used to ignore cmd entirely.

func TestHandlerToken_GetCanceled_RedirectsWithCallingAppName(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/?canceled=true", nil)
	res := httptest.NewRecorder()

	handlerToken(testBaseUrl, testCmd, 12345, false, res, req)

	location := res.Result().Header.Get("Location")
	if !strings.Contains(location, "localAppName="+testCmd) {
		t.Fatalf("expected redirect Location to carry localAppName=%s, got %q", testCmd, location)
	}
	if strings.Contains(location, "localAppName=duplo-jit") {
		t.Fatalf("redirect Location still hardcodes localAppName=duplo-jit regardless of cmd: %q", location)
	}
}

func TestHandlerToken_GetAuthorized_RedirectsWithCallingAppName(t *testing.T) {
	target := "/?t=" + url.QueryEscape("raw-opaque-token-value")
	req := httptest.NewRequest(http.MethodGet, target, nil)
	res := httptest.NewRecorder()

	handlerToken(testBaseUrl, testCmd, 12345, false, res, req)

	location := res.Result().Header.Get("Location")
	if !strings.Contains(location, "localAppName="+testCmd) {
		t.Fatalf("expected redirect Location to carry localAppName=%s, got %q", testCmd, location)
	}
}
