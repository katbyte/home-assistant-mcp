//go:build acceptance

package homeassistant_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/pandorest/client"
)

// A file is sent for a flow to use and taken back, and one is put among the home's media.
func TestFilesAreSentAndRemovedOverTheWebAPI(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()

	png, err := base64.StdEncoding.DecodeString(onePixel)
	if err != nil {
		t.Fatal(err)
	}

	// a file for whatever asks for one next, kept until it is used or taken back
	form, kind := upload(t, "suite-web.txt", "text/plain", []byte("sent by the suite"))
	sent, err := api.FileUpload.PostFileUpload(ctx, form, kind)
	if err != nil {
		t.Fatal(err)
	}
	file := textOf(said[map[string]any](t, sent.Answer)["file_id"])
	if file == "" {
		t.Fatalf("sending a file answered %v, want its id", sent.Answer)
	}
	if _, err := api.FileUpload.DeleteFileUpload(ctx, homeassistantweb.DeleteFileUploadRequest{FileId: file}); err != nil {
		t.Fatal(err)
	}

	// a picture among the home's media, which is then there to be browsed
	const folder = "media-source://media_source/local/."
	form, kind = upload(t, "suite-web.png", "image/png", png, "media_content_id", folder)
	put, err := api.MediaSource.PostMediaSourceLocalSourceUpload(ctx, form, kind)
	if err != nil {
		t.Fatal(err)
	}
	media := textOf(said[map[string]any](t, put.Answer)["media_content_id"])
	if !strings.HasSuffix(media, "/suite-web.png") {
		t.Fatalf("the picture was put at %q, want under the local media by its name", media)
	}
	if _, err := ha.MediaSourceLocalSource.Remove(ktenv.CleanupContext(t), homeassistant.MediaSourceLocalSourceRemoveFields{MediaContentId: media}); err != nil {
		t.Errorf("removing the picture: %v", err)
	}
}

// A backup is fetched whole and sent back, which the server takes as the backup it already has.
func TestABackupIsFetchedAndSentBackOverTheWebAPI(t *testing.T) {
	_, ha := live(t)
	api := web(t)
	ctx := t.Context()

	id, local := backedUp(t, ha), localBackups(t, ha)

	fetched, err := api.Backup.GetBackupDownloadByBackupId(ctx, id, homeassistantweb.GetBackupDownloadByBackupIdOptions{AgentId: local})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fetched.HttpResponse.Body.Close() }()
	tar, err := io.ReadAll(fetched.HttpResponse.Body)
	if err != nil {
		t.Fatal(err)
	}
	// a tar's name for its first file starts it, and its magic word sits at 257
	if len(tar) < 512 || !bytes.Equal(tar[257:262], []byte("ustar")) {
		t.Fatalf("the backup fetched is %d bytes and no tar", len(tar))
	}

	// one nobody has
	if _, err := api.Backup.GetBackupDownloadByBackupId(ctx, "suite-none", homeassistantweb.GetBackupDownloadByBackupIdOptions{AgentId: local}); !refusedWith(err, http.StatusNotFound) {
		t.Errorf("fetching a backup nobody has = %v, want a 404", err)
	}

	form, kind := upload(t, "suite-web.tar", "application/x-tar", tar)
	sent, err := api.Backup.PostBackupUpload(ctx, form, kind, local)
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, sent.Answer)["backup_id"]; got != id {
		t.Errorf("sent back, the backup is taken as %v, want %s", got, id)
	}
}

// The log of what went wrong is fetched as the text it is: from Home Assistant, or from the Supervisor, which keeps it when there is one.
func TestTheErrorLogIsFetchedOverTheWebAPI(t *testing.T) {
	api := web(t)

	var log *http.Response
	if slices.Contains(running(t, api), "hassio") {
		fetched, err := api.Hassio.GetHassioByPath(t.Context(), "core/logs")
		if err != nil {
			t.Fatal(err)
		}
		log = fetched.HttpResponse
	} else {
		fetched, err := api.ErrorLog.GetErrorLog(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		log = fetched.HttpResponse
	}

	defer func() { _ = log.Body.Close() }()
	if _, err := io.ReadAll(log.Body); err != nil {
		t.Fatal(err)
	}
	if kind := log.Header.Get("Content-Type"); strings.Contains(kind, "json") {
		t.Errorf("the log is sent as %s, want a file of text", kind)
	}
}

// The assistant is told what to do by name, in a sentence, and by sound, and each time does it or says what it heard.
func TestTheAssistantIsToldWhatToDoOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	state := func() any {
		read, err := api.States.GetStatesByEntityId(ctx, string(sweepLight))
		if err != nil {
			t.Fatal(err)
		}

		return said[map[string]any](t, read.Answer)["state"]
	}
	was := state()
	t.Cleanup(func() {
		service := "turn_off"
		if was == "on" {
			service = "turn_on"
		}
		_, _ = api.Services.PostServicesByDomainByService(ktenv.CleanupContext(t), "light", service, raw(t, map[string]any{"entity_id": sweepLight}))
	})

	// by the name of what to do
	if _, err := api.Intent.PostIntentHandle(ctx, homeassistantweb.PostIntentHandleRequest{Name: "HassTurnOff", Data: map[string]any{"name": sweepDevice}}); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "off" {
		t.Errorf("told to turn the light off by name, it is %v", got)
	}

	// in a sentence
	heard, err := api.Conversation.PostConversationProcess(ctx, homeassistantweb.PostConversationProcessRequest{Text: "turn on " + strings.ToLower(sweepDevice), Language: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if got := said[map[string]any](t, said[map[string]any](t, heard.Answer)["response"])["response_type"]; got != "action_done" {
		t.Errorf("the sentence was answered with a %v, want something done", got)
	}
	if got := state(); got != "on" {
		t.Errorf("told to turn the light on in a sentence, it is %v", got)
	}

	// by sound, which the pretend listener always hears the same sentence in
	can, err := api.Stt.GetSttByProvider(ctx, "stt.demo_stt")
	if err != nil {
		t.Fatal(err)
	}
	takes := said[struct {
		Formats     []string `json:"formats"`
		Codecs      []string `json:"codecs"`
		SampleRates []int    `json:"sample_rates"`
		BitRates    []int    `json:"bit_rates"`
		Channels    []int    `json:"channels"`
		Languages   []string `json:"languages"`
	}](t, can.Answer)
	if len(takes.Formats) == 0 || len(takes.Codecs) == 0 || len(takes.SampleRates) == 0 || len(takes.BitRates) == 0 || len(takes.Channels) == 0 || len(takes.Languages) == 0 {
		t.Fatalf("the pretend listener says it takes %+v, want a format, a codec, a rate, a depth, a count of channels and a language", takes)
	}
	// what kind of sound it is goes in a header, and has to be a kind the listener takes
	kind := fmt.Sprintf("format=%s; codec=%s; sample_rate=%d; bit_rate=%d; channel=%d; language=%s", takes.Formats[0], takes.Codecs[0], takes.SampleRates[0], takes.BitRates[0], takes.Channels[0], takes.Languages[0])
	spoken, err := api.Stt.PostSttByProvider(ctx, "stt.demo_stt", bytes.NewReader(make([]byte, 3200)), "audio/wav", kind)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.Stt.PostSttByProvider(ctx, "stt.demo_stt", bytes.NewReader(make([]byte, 3200)), "audio/wav", strings.Replace(kind, "format="+takes.Formats[0], "format=ogg", 1)); !refusedWith(err, http.StatusUnsupportedMediaType) {
		t.Errorf("sound of a kind the listener does not take = %v, want a 415", err)
	}
	if got := said[map[string]any](t, spoken.Answer); got["result"] != "success" || got["text"] == "" {
		t.Errorf("the sound was heard as %v, want a sentence", got)
	}
}

// A phone registers itself, and the webhook it is given answers it. One nothing listens on answers as if something did.
func TestAPhoneRegistersAndItsWebhookAnswersOverTheWebAPI(t *testing.T) {
	api := web(t)
	ctx := t.Context()

	const phone = "Suite Web Phone"
	unregister := func(ctx context.Context) {
		for _, entry := range entriesOf(ctx, t, api, "mobile_app") {
			if entry["title"] == phone {
				if _, err := api.Config.DeleteConfigConfigEntriesEntryByEntryId(ctx, textOf(entry["entry_id"])); err != nil {
					t.Errorf("unregistering the suite's phone: %v", err)
				}
			}
		}
	}
	unregister(ctx)
	t.Cleanup(func() { unregister(ktenv.CleanupContext(t)) })

	// the system's version is sent though the address does not ask for it: without one the phone registers and then fails to load
	registered, err := api.MobileApp.PostMobileAppRegistrations(ctx, homeassistantweb.PostMobileAppRegistrationsRequest{AppId: "suite.web", AppName: "Suite", AppVersion: "1", DeviceId: "suite-web-phone", DeviceName: phone, Manufacturer: "suite", Model: "none", OsName: "none", OsVersion: "1"})
	if err != nil {
		t.Fatal(err)
	}
	hook := textOf(said[map[string]any](t, registered.Answer)["webhook_id"])
	if registered.HttpResponse.StatusCode != http.StatusCreated || hook == "" {
		t.Fatalf("registering answered %d and no webhook", registered.HttpResponse.StatusCode)
	}

	// asked by either verb for the home's settings, the webhook sends them; its answers are read raw, which a decoded answer is not kept for unasked
	kept := client.KeepAnswers(ctx)
	ask := func() io.Reader { return strings.NewReader(`{"type": "get_config"}`) }
	posted, err := api.Webhook.PostWebhookByWebhookId(kept, hook, ask(), "application/json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = posted.HttpResponse.Body.Close() }()
	if body, _ := io.ReadAll(posted.HttpResponse.Body); !bytes.Contains(body, []byte(`"version":"2026.12.1"`)) {
		t.Errorf("the webhook answered %.200s, want the home's settings", body)
	}
	put, err := api.Webhook.PutWebhookByWebhookId(kept, hook, ask(), "application/json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = put.HttpResponse.Body.Close() }()

	// one nothing listens on is answered as done, with nothing
	nothing, err := api.Webhook.PostWebhookByWebhookId(kept, "suite-none", ask(), "application/json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nothing.HttpResponse.Body.Close() }()
	if body, _ := io.ReadAll(nothing.HttpResponse.Body); len(body) != 0 {
		t.Errorf("a webhook nothing listens on answered %.200s, want nothing", body)
	}
}
