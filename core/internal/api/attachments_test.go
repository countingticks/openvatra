package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/countingticks/openvatra/core/internal/attachments"
	"github.com/countingticks/openvatra/core/internal/event"
	"github.com/countingticks/openvatra/core/internal/store"
)

// newAttachmentsHandler is the handler with an attachments service over a real store and folder.
func newAttachmentsHandler(t *testing.T) http.Handler {
	t.Helper()
	h, _ := newAttachmentsHandlerOn(t)
	return h
}

// newAttachmentsHandlerOn is newAttachmentsHandler together with its store.
func newAttachmentsHandlerOn(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir(), event.NewBus(16))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	files := attachments.New(attachments.Config{Dir: t.TempDir(), Store: st})
	return testHandler(t, Deps{Attachments: files, Log: st.Log()}), st
}

// multipartBody builds an upload: the file part when name is set, then the other fields.
func multipartBody(t *testing.T, name string, data []byte, fields map[string]string) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if name != "" {
		part, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), &buf
}

func uploadTo(t *testing.T, h http.Handler, name string, data []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	contentType, body := multipartBody(t, name, data, fields)
	req := httptest.NewRequest(http.MethodPost, "/api/attachments", body)
	req.Host = "127.0.0.1:53121"
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func uploaded(t *testing.T, rec *httptest.ResponseRecorder) event.Attachment {
	t.Helper()
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}
	var a event.Attachment
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func testDocx(t *testing.T, documentXML string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(documentXML)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadAnswersMetadataAndTheRoutesReadItBack(t *testing.T) {
	h := newAttachmentsHandler(t)
	a := uploaded(t, uploadTo(t, h, "notes.md", []byte("# Notes\nhello"), nil))
	if a.ID == "" || a.Kind != "text" || a.Name != "notes.md" || a.Size != 13 || a.Tokens == 0 {
		t.Fatalf("upload = %+v", a)
	}

	rec := callHandler(h, http.MethodGet, "/api/attachments/"+a.ID, "")
	var got event.Attachment
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got != a {
		t.Fatalf("get = %d %s, want %+v", rec.Code, rec.Body, a)
	}

	rec = callHandler(h, http.MethodGet, "/api/attachments/"+a.ID+"/content", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "# Notes\nhello" {
		t.Fatalf("content = %d %q", rec.Code, rec.Body)
	}
	if ct, sniff := rec.Header().Get("Content-Type"), rec.Header().Get("X-Content-Type-Options"); ct != "text/plain; charset=utf-8" || sniff != "nosniff" {
		t.Fatalf("headers = %q, %q", ct, sniff)
	}
}

func TestUploadOfAWordFileServesItsText(t *testing.T) {
	h := newAttachmentsHandler(t)
	doc := testDocx(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+
		`<w:p><w:r><w:t>Hello Word</w:t></w:r></w:p></w:body></w:document>`)
	a := uploaded(t, uploadTo(t, h, "report.docx", doc, nil))
	rec := callHandler(h, http.MethodGet, "/api/attachments/"+a.ID+"/content", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "Hello Word" {
		t.Fatalf("content = %d %q", rec.Code, rec.Body)
	}
}

func TestUploadErrors(t *testing.T) {
	h := newAttachmentsHandler(t)
	for name, tc := range map[string]struct {
		file   string
		data   []byte
		fields map[string]string
		status int
		code   string
	}{
		"unknown chat":  {"a.txt", []byte("hi"), map[string]string{"chatId": store.NewID()}, 404, "chat_not_found"},
		"a GIF":         {"photo.gif", []byte("GIF89a"), nil, 415, "attachment_type"},
		"a damaged PNG": {"photo.png", []byte("\x89PNG\r\n\x1a\n"), nil, 422, "attachment_unreadable"},
		"a huge image":  {"photo.png", testPNG(t, 4097, 1), nil, 413, "attachment_too_large"},
		"whitespace":    {"a.txt", []byte("  \n "), nil, 422, "attachment_empty"},
		"a broken docx": {"a.docx", []byte("not a zip"), nil, 422, "attachment_unreadable"},
		"over 21 MB":    {"a.txt", bytes.Repeat([]byte("a"), 22<<20), nil, 413, "attachment_too_large"},
		"no file part":  {"", nil, map[string]string{"chatId": ""}, 400, "bad_request"},
		"source x":      {"a.txt", []byte("hi"), map[string]string{"source": "x"}, 400, "bad_request"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := uploadTo(t, h, tc.file, tc.data, tc.fields)
			wantErrorCode(t, rec, tc.status, tc.code)
		})
	}
	rec := uploadTo(t, h, "photo.gif", []byte("GIF89a"), nil)
	if msg := errorBody(t, rec)["message"]; msg != "This file type can't be attached." {
		t.Errorf("message = %q", msg)
	}
}

// testPNG is an opaque w × h PNG.
func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadOfAnImageAnswersItsMetadata(t *testing.T) {
	h := newAttachmentsHandler(t)
	a := uploaded(t, uploadTo(t, h, "shot.png", testPNG(t, 10, 10), nil))
	if a.Kind != "image" || a.Mime != "image/png" || a.Tokens != 768 {
		t.Fatalf("upload = %+v", a)
	}
}

func TestUploadOfABodyThatIsNotMultipartIsBadRequest(t *testing.T) {
	h := newAttachmentsHandler(t)
	wantErrorCode(t, callHandler(h, http.MethodPost, "/api/attachments", `{"file":"x"}`), 400, "bad_request")
}

func TestGetOfAnUnknownAttachmentIsNotFound(t *testing.T) {
	h := newAttachmentsHandler(t)
	for _, path := range []string{"/api/attachments/" + store.NewID(), "/api/attachments/" + store.NewID() + "/content"} {
		wantErrorCode(t, callHandler(h, http.MethodGet, path, ""), 404, "attachment_not_found")
	}
}

func TestAttachmentRoutesWithoutTheServiceAnswer503(t *testing.T) {
	h := testHandler(t, Deps{})
	id := store.NewID()
	wantErrorCode(t, uploadTo(t, h, "a.txt", []byte("hi"), nil), 503, "chat_unavailable")
	wantErrorCode(t, callHandler(h, http.MethodGet, "/api/attachments/"+id, ""), 503, "chat_unavailable")
	wantErrorCode(t, callHandler(h, http.MethodGet, "/api/attachments/"+id+"/content", ""), 503, "chat_unavailable")
	wantErrorCode(t, callHandler(h, http.MethodDelete, "/api/attachments/"+id, ""), 503, "chat_unavailable")
}

func TestDeleteAnUnsentUpload(t *testing.T) {
	h := newAttachmentsHandler(t)
	a := uploaded(t, uploadTo(t, h, "notes.md", []byte("hello"), nil))
	if rec := callHandler(h, http.MethodDelete, "/api/attachments/"+a.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, callHandler(h, http.MethodGet, "/api/attachments/"+a.ID, ""), 404, "attachment_not_found")
}

func TestDeleteOfASentUploadIsInUse(t *testing.T) {
	h, st := newAttachmentsHandlerOn(t)
	a := uploaded(t, uploadTo(t, h, "notes.md", []byte("hello"), nil))
	chatID, req := store.NewID(), store.NewID()
	if _, err := st.Log().Append(t.Context(), "chat:"+chatID, event.ChatCreated{Model: "m1", Profile: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Log().Append(t.Context(), "run:"+store.NewID(),
		event.RunQueued{ChatID: chatID, Profile: "chat", Model: "m1", Origin: "user", RequestID: req},
		event.InputReceived{ChatID: chatID, Text: "see", RequestID: req, Attachments: []event.Attachment{a}}); err != nil {
		t.Fatal(err)
	}
	wantErrorCode(t, callHandler(h, http.MethodDelete, "/api/attachments/"+a.ID, ""), 409, "attachment_in_use")
	if rec := callHandler(h, http.MethodGet, "/api/attachments/"+a.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("get = %d %s", rec.Code, rec.Body)
	}
}

func TestDeleteOfAnUnknownAttachmentIsNotFound(t *testing.T) {
	h := newAttachmentsHandler(t)
	wantErrorCode(t, callHandler(h, http.MethodDelete, "/api/attachments/"+store.NewID(), ""), 404, "attachment_not_found")
}

func TestUploadWithoutATokenIsUnauthorized(t *testing.T) {
	h := newAttachmentsHandler(t)
	contentType, body := multipartBody(t, "a.txt", []byte("hi"), nil)
	req := httptest.NewRequest(http.MethodPost, "/api/attachments", body)
	req.Host = "127.0.0.1:53121"
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	wantErrorCode(t, rec, http.StatusUnauthorized, "unauthorized")
}

func TestContentOfAnImage(t *testing.T) {
	h := newAttachmentsHandler(t)
	data := testPNG(t, 1000, 500)
	a := uploaded(t, uploadTo(t, h, "big.png", data, nil))
	path := "/api/attachments/" + a.ID + "/content"

	rec := callHandler(h, http.MethodGet, path, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(rec.Body.Bytes(), data) {
		t.Fatalf("content = %d %q, %d bytes", rec.Code, rec.Header(), rec.Body.Len())
	}

	rec = callHandler(h, http.MethodGet, path+"?thumb=1", "")
	cfg, err := png.DecodeConfig(rec.Body)
	if rec.Code != http.StatusOK || err != nil || cfg.Width != 512 || cfg.Height != 256 {
		t.Fatalf("thumb = %d, %+v, %v", rec.Code, cfg, err)
	}

	text := uploaded(t, uploadTo(t, h, "a.txt", []byte("hello"), nil))
	rec = callHandler(h, http.MethodGet, "/api/attachments/"+text.ID+"/content?thumb=1", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("text with thumb = %d %q", rec.Code, rec.Body)
	}
}
