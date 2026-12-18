package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/skratchdot/open-golang/open"
	"golang.org/x/term"
)

type TokenResult struct {
	Token string `json:"token"`
	OTP   string `json:"otp,omitempty"`
	err   error
}

// otpCallbackPath is the route with facility for OTP, used by admin logins that require it
// (SystemFeatures.IsOtpNeeded). The legacy "/" route carries only a raw token, no OTP support.
const otpCallbackPath = "/v2/callbackWithOtp"

// verifyTokenRedirectURL builds the browser-navigation handoff URL back to the portal's
// verify-token page, mirroring the localAppName/localPort the page was originally opened with
// (see getInteractiveUrl) so it re-renders the local-app confirmation screen for whichever app
// actually initiated the request (duplo-jit, helpdesk-k8s, duplo-aws-credential-process, ...),
// not a hardcoded one. `success=false` is the cancellation counterpart to the pre-existing
// `success=true` used on a completed Authorize.
func verifyTokenRedirectURL(baseUrl, cmd string, localPort int, admin, success bool) string {
	adminFlag := ""
	if admin {
		adminFlag = "&isAdmin=true"
	}
	return fmt.Sprintf("%s/app/user/verify-token?localAppName=%s&localPort=%d%s&success=%t", baseUrl, cmd, localPort, adminFlag, success)
}

func handlerToken(baseUrl, cmd string, localPort int, admin bool, res http.ResponseWriter, req *http.Request) (completed bool, result TokenResult) {
	// Only allow the specified Duplo to give us creds.
	res.Header().Add("Access-Control-Allow-Origin", baseUrl)
	res.Header().Add("Access-Control-Allow-Headers", "X-Requested-With, Accept, Content-Type")

	// Check if this is a GET request carrying the token (or a cancellation) in the query string.
	if req.Method == "GET" {
		// Explicit cancellation signal from the "Cancel" button (duplo-ui's cancelAccess(),
		// isRedirectFlow branch) — mirrors the success redirect below via the same browser
		// navigation handoff, instead of the cross-origin POST that flow used to fall back to.
		// That POST targets a loopback port from a public page, silently blocked by Chrome's
		// Private Network Access preflight (and before it, Safari — DUPLO-30492): duplo-jit never
		// learned Cancel was clicked and waited out its full timeout, so the CLI retried and
		// reopened the browser. See DUPLOAI-6247.
		if req.URL.Query().Get("canceled") == "true" {
			http.Redirect(res, req, verifyTokenRedirectURL(baseUrl, cmd, localPort, admin, false), http.StatusFound)
			return true, TokenResult{err: errors.New("canceled")}
		}

		token := req.URL.Query().Get("t")
		if token == "" {
			// If the token is missing, return an error response. Also fail the waiting caller
			// instead of silently completing with an empty (zero-error) token — a malformed
			// request here previously resolved as if authentication had succeeded.
			http.Error(res, "missing token", http.StatusBadRequest)
			return true, TokenResult{err: errors.New("missing token")}
		}
		// URL-decode the token.
		decodedToken, err := url.QueryUnescape(token)
		if err != nil {
			http.Error(res, "invalid token encoding", http.StatusBadRequest)
			return true, TokenResult{err: fmt.Errorf("invalid token encoding: %w", err)}
		}
		// Issue an HTTP redirect back to Duplo with success=true.
		http.Redirect(res, req, verifyTokenRedirectURL(baseUrl, cmd, localPort, admin, true), http.StatusFound)
		return true, classifyTokenBytes(req.URL.Path, []byte(decodedToken))
	}

	// If it's a POST request, use legacy behavior.
	if req.Method == "POST" {
		defer func() { _ = req.Body.Close() }()
		// Authorize by checking the Origin.
		origin := req.Header.Get("Origin")
		var tokenBytes []byte
		var err error
		if origin != baseUrl {
			err = fmt.Errorf("unauthorized origin: %s", origin)
		} else {
			tokenBytes, err = io.ReadAll(req.Body)
		}
		completed = true
		status := "done"
		if err != nil {
			res.WriteHeader(500)
			status = "failed"
			result = TokenResult{err: err}
		} else {
			// classifyTokenBytes already treats an empty body (the "Cancel" button's legacy,
			// pre-redirect-flow POST callback) as a canceled error rather than a successful
			// empty token — reuse it here instead of letting this route return a silently
			// "successful" empty TokenResult the way it used to.
			result = classifyTokenBytes(req.URL.Path, tokenBytes)
		}
		_, _ = fmt.Fprintf(res, "\"%s\"\n", status)
		return completed, result
	}

	// For any other method, return a 405 Method Not Allowed.
	res.WriteHeader(http.StatusMethodNotAllowed)
	return false, TokenResult{}
}

func TokenViaListener(baseUrl string, admin bool, cmd string, port int, timeout time.Duration) TokenResult {
	cooldownDuration, cooldownEnabled := IsAuthCooldownEnabled()
	isTTY := term.IsTerminal(int(os.Stderr.Fd()))

	openBrowser := true
	listenPort := port

	// If auth cooldown is enabled and we are NOT in a TTY (i.e. automated caller like
	// kubectl), check before creating the listener. TTY callers (user at terminal)
	// always bypass the cooldown for immediate access.
	if cooldownEnabled && !isTTY {
		var earlyResult *TokenResult
		listenPort, openBrowser, timeout, earlyResult = checkCooldownBeforeListen(baseUrl, admin, cmd, port, cooldownDuration)
		if earlyResult != nil {
			return *earlyResult
		}
	} else if cooldownEnabled {
		log.Printf("auth cooldown: TTY detected, bypassing cooldown for %s", GetHostCacheKey(baseUrl))
	}

	// Create the listener.
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort))
	if err != nil {
		if listenPort != 0 && listenPort != port {
			return recoverRelayBindFailure(baseUrl, admin, cmd, port, listenPort, cooldownDuration)
		}
		return TokenResult{err: err}
	}

	// Get the port being listened to.
	localPort := listener.Addr().(*net.TCPAddr).Port

	// Set or update cooldown now that we have the port.
	if cooldownEnabled && !isTTY {
		if result := acquireOrUpdateCooldown(baseUrl, admin, cmd, port, localPort, openBrowser, cooldownDuration, listener); result != nil {
			return *result
		}
	}

	// Run the HTTP server on localhost.
	done := make(chan TokenResult)
	go func() {
		mux := http.NewServeMux()

		// handlerToken already classifies the result (success, canceled, or error) for both
		// routes below — complete identically, whichever path the browser called back on.
		complete := func(res http.ResponseWriter, req *http.Request) {
			completed, result := handlerToken(baseUrl, cmd, localPort, admin, res, req)

			// If we are done, send the result to the channel.
			if completed {
				done <- result
			}
		}

		// legacy API, with no facility for OTP
		mux.HandleFunc("/", complete)

		// API with facility for OTP
		mux.HandleFunc(otpCallbackPath, complete)

		_ = http.Serve(listener, mux)
	}()

	// Open the browser only for fresh starts (not port-reuse relays).
	if openBrowser {
		url := getInteractiveUrl(admin, baseUrl, cmd, localPort)
		err = open.Run(url)
		DieIf(err, "failed to open interactive browser session")
	} else {
		log.Printf("auth cooldown: relay — listening on port %d for existing browser tab", localPort)
	}

	// Wait for the token result, and return it.
	select {
	case tokenResult := <-done:
		if tokenResult.err == nil {
			ClearAuthCooldown(baseUrl, admin)
		}
		return tokenResult
	case <-time.After(timeout):
		_ = listener.Close()
		return TokenResult{err: errors.New("timed out")}
	}
}

// classifyTokenBytes parses tokenBytes according to the route it arrived on, regardless of
// whether the request was a GET (query-string token) or POST (request body) — handlerToken
// shares one listener across both HTTP methods for each route (see TokenViaListener's `complete`).
// otpCallbackPath carries JSON {token, otp}; the legacy "/" route carries the raw token verbatim.
// Both treat an empty payload as a cancellation, never a silently "successful" empty token.
func classifyTokenBytes(path string, tokenBytes []byte) TokenResult {
	if path == otpCallbackPath {
		return getTokenResult(tokenBytes)
	}
	if len(tokenBytes) == 0 {
		return TokenResult{err: errors.New("canceled")}
	}
	return TokenResult{Token: string(tokenBytes)}
}

func getTokenResult(tokenBytes []byte) TokenResult {
	tokenResult := TokenResult{}
	if len(tokenBytes) == 0 {
		tokenResult.err = errors.New("canceled")
	} else {
		err := json.Unmarshal(tokenBytes, &tokenResult)
		if err != nil {
			message := fmt.Sprintf("%s: cannot unmarshal response from JSON: %s", otpCallbackPath, err.Error())
			tokenResult.err = errors.New(message)
		}
	}
	return tokenResult
}

func getInteractiveUrl(admin bool, baseUrl string, cmd string, localPort int) string {
	adminFlag := ""
	if admin {
		adminFlag = "&isAdmin=true"
	}
	url := fmt.Sprintf("%s/app/user/verify-token?localAppName=%s&localPort=%d%s&redirect=true", baseUrl, cmd, localPort, adminFlag)
	return url
}

func MustTokenInteractive(host string, admin bool, cmd string, port int) (tokenResult TokenResult) {
	tokenResult = TokenViaListener(host, admin, cmd, port, 180*time.Second)
	DieIf(tokenResult.err, "failed to get token from interactive session (timed out or canceled)")
	return
}
