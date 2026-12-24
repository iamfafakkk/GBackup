package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"

	"gobackup-web/internal/models"
)

const gdriveOAuthCallbackPath = "/api/oauth/gdrive/callback"

func (s *Server) oauthRedirectURI(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); proto != "" {
		scheme = proto
	}
	return scheme + "://" + r.Host + gdriveOAuthCallbackPath
}

func (s *Server) signOAuthState(destID string, exp time.Time) string {
	payload := destID + "|" + strconv.FormatInt(exp.Unix(), 10)
	mac := hmac.New(sha256.New, s.auth.Secret)
	mac.Write([]byte("gdrive-oauth|" + payload))
	return payload + "|" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyOAuthState(state string) (string, bool) {
	parts := strings.Split(state, "|")
	if len(parts) != 3 {
		return "", false
	}
	destID, expStr, sig := parts[0], parts[1], parts[2]
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || destID == "" || time.Now().Unix() > exp {
		return "", false
	}
	mac := hmac.New(sha256.New, s.auth.Secret)
	mac.Write([]byte("gdrive-oauth|" + destID + "|" + expStr))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		return "", false
	}
	return destID, true
}

func gdriveOAuthConfig(d models.Destination, redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     strings.TrimSpace(d.OAuthClientID),
		ClientSecret: strings.TrimSpace(d.OAuthClientSecret),
		RedirectURL:  redirectURI,
		Scopes:       []string{drive.DriveScope},
		Endpoint:     google.Endpoint,
	}
}

func gdriveRedirectResult(w http.ResponseWriter, r *http.Request, msg string) {
	q := url.Values{}
	q.Set("page", "destinations")
	if msg == "" {
		q.Set("gdrive", "connected")
	} else {
		q.Set("gdrive_error", msg)
	}
	http.Redirect(w, r, "/?"+q.Encode(), http.StatusFound)
}

func (s *Server) handleGDriveOAuthStart(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		gdriveRedirectResult(w, r, "destinasi tidak ditemukan")
		return
	}
	d, ok := s.store.GetDestination(id)
	if !ok || d.Type != models.DestGDrive {
		gdriveRedirectResult(w, r, "destinasi Google Drive tidak ditemukan")
		return
	}
	if strings.TrimSpace(d.OAuthClientID) == "" || strings.TrimSpace(d.OAuthClientSecret) == "" {
		gdriveRedirectResult(w, r, "OAuth Client ID dan Client Secret wajib diisi dan disimpan dulu")
		return
	}
	state := s.signOAuthState(d.ID, time.Now().Add(15*time.Minute))
	cfg := gdriveOAuthConfig(d, s.oauthRedirectURI(r))
	http.Redirect(w, r, cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce), http.StatusFound)
}

func (s *Server) handleGDriveOAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if errCode := q.Get("error"); errCode != "" {
		msg := "akses Google ditolak: " + errCode
		if desc := q.Get("error_description"); desc != "" {
			msg = desc
		}
		gdriveRedirectResult(w, r, msg)
		return
	}
	destID, ok := s.verifyOAuthState(q.Get("state"))
	if !ok {
		gdriveRedirectResult(w, r, "state OAuth tidak valid atau kedaluwarsa, coba hubungkan ulang")
		return
	}
	d, ok := s.store.GetDestination(destID)
	if !ok || d.Type != models.DestGDrive {
		gdriveRedirectResult(w, r, "destinasi Google Drive tidak ditemukan")
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		gdriveRedirectResult(w, r, "kode otorisasi Google kosong")
		return
	}
	cfg := gdriveOAuthConfig(d, s.oauthRedirectURI(r))
	tok, err := cfg.Exchange(r.Context(), code)
	if err != nil {
		gdriveRedirectResult(w, r, "gagal menukar kode OAuth: "+err.Error())
		return
	}
	if strings.TrimSpace(tok.RefreshToken) == "" {
		gdriveRedirectResult(w, r, "Google tidak mengirim refresh token; cabut akses aplikasi di pengaturan akun Google lalu hubungkan ulang")
		return
	}
	if err := s.store.UpdateDestinationOAuth(d.ID, tok.RefreshToken); err != nil {
		gdriveRedirectResult(w, r, "gagal menyimpan token OAuth: "+err.Error())
		return
	}
	gdriveRedirectResult(w, r, "")
}

func (s *Server) handleGDriveOAuthDisconnect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d, ok := s.store.GetDestination(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "destinasi tidak ditemukan"})
		return
	}
	if d.Type != models.DestGDrive {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "destinasi bukan Google Drive"})
		return
	}
	if err := s.store.UpdateDestinationOAuth(id, ""); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
