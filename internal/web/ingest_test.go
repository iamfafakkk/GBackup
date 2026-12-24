package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"gbackup-web/internal/models"
	"gbackup-web/internal/scheduler"
	"gbackup-web/internal/store"
)

func newTestIngestServer(t *testing.T) (http.Handler, *store.Store, *scheduler.Scheduler, AuthConfig) {
	t.Helper()
	t.Setenv("MASTER_KEY", "test-master-key")
	st, err := store.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.CreateInitialAdmin("admin", "x"); err != nil {
		t.Fatal(err)
	}
	auth := AuthConfig{Secret: []byte("test-secret")}
	sched := scheduler.New(st, filepath.Join(t.TempDir(), "tmp"))
	srv := NewServer(st, sched, auth)
	return srv.Routes(), st, sched, auth
}

func authCookie(auth AuthConfig) *http.Cookie {
	return &http.Cookie{Name: sessionCookieName, Value: auth.SignSession("admin")}
}

func doJSON(t *testing.T, h http.Handler, method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func makeMultipart(t *testing.T, filename, content string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func postIngest(t *testing.T, h http.Handler, jobID, token, idemKey, source, filename, content string) *httptest.ResponseRecorder {
	t.Helper()
	body, ct := makeMultipart(t, filename, content)
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/"+jobID+"?source="+source, body)
	req.Header.Set("Content-Type", ct)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func rotateToken(t *testing.T, h http.Handler, jobID string, cookie *http.Cookie) string {
	t.Helper()
	rec := doJSON(t, h, http.MethodPost, "/api/jobs/"+jobID+"/ingest-token", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate token: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Token == "" {
		t.Fatalf("invalid token response: %s", rec.Body.String())
	}
	return out.Token
}

func waitRunFinished(t *testing.T, st *store.Store, runID string) models.BackupRun {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range st.ListRuns(50) {
			if r.ID == runID && r.Status != "running" {
				return r
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("run %s tidak selesai", runID)
	return models.BackupRun{}
}

func parseRunID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		RunID  string `json:"run_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.RunID == "" || out.Status != "accepted" {
		t.Fatalf("invalid ingest response: %s", rec.Body.String())
	}
	return out.RunID
}

func TestIngestTokenAuthIdempotencyAndRotation(t *testing.T) {
	h, st, _, auth := newTestIngestServer(t)
	job, err := st.UpsertJob(models.BackupJob{
		Name:           "GOLTKIT",
		Type:           models.JobIngest,
		Enabled:        true,
		DestinationIDs: []string{"missing-dest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := authCookie(auth)
	token := rotateToken(t, h, job.ID, cookie)

	if rec := postIngest(t, h, job.ID, "", "k0", "tenant1/12", "startrun.dat", "data"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token: got %d", rec.Code)
	}
	if rec := postIngest(t, h, job.ID, "gbk_wrong", "k0", "tenant1/12", "startrun.dat", "data"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: got %d", rec.Code)
	}

	rec := postIngest(t, h, job.ID, token, "idem-1", "tenant1/12", "startrun.dat", "data-1")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid ingest: status=%d body=%s", rec.Code, rec.Body.String())
	}
	runID := parseRunID(t, rec)
	run := waitRunFinished(t, st, runID)
	if run.Trigger != "ingest" || run.JobType != models.JobIngest || run.ChecksumSHA256 == "" {
		t.Fatalf("unexpected run: %+v", run)
	}

	recDup := postIngest(t, h, job.ID, token, "idem-1", "tenant1/12", "startrun.dat", "data-1")
	if recDup.Code != http.StatusAccepted {
		t.Fatalf("duplicate ingest status=%d body=%s", recDup.Code, recDup.Body.String())
	}
	if got := parseRunID(t, recDup); got != runID {
		t.Fatalf("duplicate returned run %s, want %s", got, runID)
	}

	token2 := rotateToken(t, h, job.ID, cookie)
	if rec := postIngest(t, h, job.ID, token, "idem-old", "tenant1/12", "startrun.dat", "x"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token after rotate: got %d", rec.Code)
	}
	if rec := postIngest(t, h, job.ID, token2, "idem-2", "tenant1/12", "startrun.dat", "data-2"); rec.Code != http.StatusAccepted {
		t.Fatalf("new token ingest: status=%d body=%s", rec.Code, rec.Body.String())
	} else {
		waitRunFinished(t, st, parseRunID(t, rec))
	}

	if rec := postIngest(t, h, job.ID, token2, "idem-empty", "tenant1/12", "startrun.dat", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty file: got %d body=%s", rec.Code, rec.Body.String())
	}

	cur, _ := st.GetJob(job.ID)
	cur.Enabled = false
	if _, err := st.UpsertJob(cur); err != nil {
		t.Fatal(err)
	}
	if rec := postIngest(t, h, job.ID, token2, "idem-disabled", "tenant1/12", "startrun.dat", "data"); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled job: got %d", rec.Code)
	}
	cur.Enabled = true
	if _, err := st.UpsertJob(cur); err != nil {
		t.Fatal(err)
	}

	body, ct := makeMultipart(t, "startrun.dat", "data")
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/"+job.ID, body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Authorization", "Bearer "+token2)
	req.ContentLength = maxIngestBytes + 1
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, req)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized content-length: got %d", recBig.Code)
	}
}

func TestIngestJobSaveRules(t *testing.T) {
	h, _, _, auth := newTestIngestServer(t)
	cookie := authCookie(auth)

	rec := doJSON(t, h, http.MethodPost, "/api/jobs", map[string]any{
		"name":            "Push",
		"type":            "ingest",
		"enabled":         true,
		"schedule":        "0 2 * * *",
		"destination_ids": []string{"dest1"},
	}, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ingest with schedule should fail, got %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, h, http.MethodPost, "/api/jobs", map[string]any{
		"name":            "Push",
		"type":            "ingest",
		"enabled":         true,
		"destination_ids": []string{},
	}, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ingest without destination should fail, got %d", rec.Code)
	}

	rec = doJSON(t, h, http.MethodPost, "/api/jobs", map[string]any{
		"name":            "Push",
		"type":            "ingest",
		"enabled":         true,
		"destination_ids": []string{"dest1"},
	}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid ingest save: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var saved models.BackupJob
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Schedule != "" || saved.HasIngestToken {
		t.Fatalf("unexpected saved job: %+v", saved)
	}

	rec = doJSON(t, h, http.MethodPost, "/api/jobs/"+saved.ID+"/run", nil, cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("run ingest job should fail, got %d", rec.Code)
	}

	rec = doJSON(t, h, http.MethodPost, "/api/jobs/"+saved.ID+"/ingest-token", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("rotate token without session: got %d", rec.Code)
	}
}
