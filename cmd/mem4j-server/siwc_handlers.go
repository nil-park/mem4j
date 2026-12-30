package main

import (
	"net/http"

	"github.com/nil-park/mem4j/internal/recall"
	"github.com/nil-park/mem4j/internal/remote"
	"github.com/nil-park/mem4j/internal/siwc"
)

func (s *server) handleSignInCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	_, err := s.ensureAccessToken(ctx)
	out := remote.SignInCheck{State: recall.SignInStateOf(err)}
	if err != nil {
		s.logger.Warn("ChatGPT sign-in check failed", "error", err)
		out.Error = err.Error()
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *server) handleSIWCStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	status, err := s.siwc.Status(ctx)
	if err != nil {
		s.writeFailure(w, r, "read ChatGPT sign-in", err)
		return
	}
	s.writeJSON(w, http.StatusOK, status)
}

func (s *server) handleSIWCPing(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	res, err := s.siwc.Ping(ctx)
	s.logRenewal(res.Refreshed, res.RefreshDuration)
	if err != nil {
		s.writeFailure(w, r, "ChatGPT ping", err)
		return
	}
	s.writeJSON(w, http.StatusOK, remote.PingResponse(res))
}

func (s *server) handleAccessToken(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	token, err := s.ensureAccessToken(ctx)
	if err != nil {
		s.writeFailure(w, r, "issue ChatGPT access token", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, remote.AccessTokenResponse{AccessToken: token.AccessToken, ExpiresAt: token.ExpiresAt})
}

func (s *server) handleSIWCLogout(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	res, err := s.siwc.Logout(ctx)
	if err != nil {
		s.writeFailure(w, r, "ChatGPT sign-out", err)
		return
	}
	out := remote.LogoutResponse{
		AlreadySignedOut:    res.AlreadySignedOut,
		RevocationConfirmed: res.RevocationConfirmed,
		RevocationSkipped:   res.RevocationSkipped,
	}
	if res.RevocationErr != nil {
		out.RevocationError = res.RevocationErr.Error()
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *server) handleLoginBegin(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := withTimeout(r)
	defer cancel()
	registration, err := s.siwc.BeginLogin(ctx)
	if err != nil {
		s.writeFailure(w, r, "start ChatGPT sign-in", err)
		return
	}
	s.writeJSON(w, http.StatusOK, registration)
}

func (s *server) handleLoginClient(w http.ResponseWriter, r *http.Request) {
	var in remote.SaveClientIDRequest
	if !s.decodeRequest(w, r, &in) {
		return
	}
	if in.ClientID == "" {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "client ID is required"})
		return
	}
	ctx, cancel := withTimeout(r)
	defer cancel()
	if err := s.siwc.SaveClientID(ctx, in.ClientID); err != nil {
		s.writeFailure(w, r, "save ChatGPT client ID", err)
		return
	}
	s.writeJSON(w, http.StatusOK, struct{}{})
}

func (s *server) handleLoginFinish(w http.ResponseWriter, r *http.Request) {
	var in siwc.LoginResult
	if !s.decodeRequest(w, r, &in) {
		return
	}
	if in.ClientID == "" || in.Subject == "" || in.AccessToken == "" {
		s.writeJSON(w, http.StatusBadRequest, remote.Failure{Error: "client ID, subject, and access token are required"})
		return
	}
	ctx, cancel := withTimeout(r)
	defer cancel()
	status, err := s.siwc.FinishLogin(ctx, in)
	if err != nil {
		s.writeFailure(w, r, "save ChatGPT sign-in", err)
		return
	}
	s.writeJSON(w, http.StatusOK, status)
}
