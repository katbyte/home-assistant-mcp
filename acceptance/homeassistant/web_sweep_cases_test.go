//go:build acceptance

package homeassistant_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"mime/multipart"
	"net/textproto"
	"path"
	"slices"
	"testing"
	"time"

	ktenv "github.com/katbyte/go-kt/test/env"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/pandorest/client"
	"github.com/katbyte/pandorest/sweep"
)

// What the web suite makes is named so that a run cut short leaves nothing the next one trips on: each is written over or removed first.
const (
	webAutomation = "suite_web_automation"
	webScript     = "suite_web_script"
	webScene      = "suite_web_scene"
	webItem       = "Suite Web Item"
	webBackup     = "Suite Web Backup"
)

// onePixel is the smallest picture there is: one see-through dot.
const onePixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

// raw is a value as the JSON a body of anything takes.
func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()

	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return data
}

// upload is a file of some kind as the form an upload takes, with the form's other fields before it, and the form's content type.
func upload(t *testing.T, name, kind string, content []byte, fields ...string) (body *bytes.Buffer, contentType string) {
	t.Helper()

	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	for i := 0; i+1 < len(fields); i += 2 {
		if err := w.WriteField(fields[i], fields[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	part, err := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": name})}, "Content-Type": {kind}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return &form, w.FormDataContentType()
}

// startLogin starts a login with a name and password, and answers the flow's id. Who checks the password is named as a pair, the second of
// which is null for the only one a home has.
func startLogin(ctx context.Context, t *testing.T, api *homeassistantwebclient.Client) string {
	t.Helper()

	flow, err := api.Auth.PostAuthLoginFlow(ctx, homeassistantweb.PostAuthLoginFlowRequest{ClientId: env.Server + "/", Handler: []*string{new("homeassistant"), nil}, RedirectUri: env.Server + "/"})
	if err != nil || flow.LoginFlowResult == nil || flow.FlowId == "" {
		t.Fatalf("starting a login answered no flow: %v", err)
	}

	return flow.FlowId
}

// webPlanted is what the web sweep made or found on the pretend home for the read addresses to ask about.
type webPlanted struct {
	// the kitchen sink integration's entry, which has options, parts of its own and a repair to walk through
	entry string
	// one flow of each kind, started and left waiting
	flow, options, subentry, repair, login string
	// an integration that hands out diagnostics, with its entry
	diagnosed, diagnosedEntry, diagnosedDevice string
	// a backup made, and where it is kept
	backup, local string
	picture       string
	spoken        string
}

// flowID is the id of the flow an answer is about.
func flowID(t *testing.T, answer any) string {
	t.Helper()

	id := textOf(said[map[string]any](t, answer)["flow_id"])
	if id == "" {
		t.Fatalf("no flow was started: %v", answer)
	}

	return id
}

// webPlant makes what the read addresses need to have something to answer with, all of it removed when the test ends.
func webPlant(t *testing.T, api *homeassistantwebclient.Client, ha *homeassistantclient.Client) webPlanted {
	t.Helper()

	ctx := t.Context()
	after := ktenv.CleanupContext(t)
	var p webPlanted

	// an automation, a script and a scene, each kept in its file
	if _, err := api.Config.PostConfigAutomationConfigByConfigKey(ctx, webAutomation, raw(t, map[string]any{"alias": "Suite Web Automation", "triggers": []any{map[string]any{"trigger": "event", "event_type": "suite_web_never"}}, "actions": []any{}})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigAutomationConfigByConfigKey(after, webAutomation) })
	if _, err := api.Config.PostConfigScriptConfigByConfigKey(ctx, webScript, raw(t, map[string]any{"alias": "Suite Web Script", "sequence": []any{}})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigScriptConfigByConfigKey(after, webScript) })
	if _, err := api.Config.PostConfigSceneConfigByConfigKey(ctx, webScene, raw(t, map[string]any{"name": "Suite Web Scene", "entities": map[string]any{}})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigSceneConfigByConfigKey(after, webScene) })

	// the kitchen sink's entry
	entries, err := api.Config.GetConfigConfigEntriesEntry(ctx, homeassistantweb.GetConfigConfigEntriesEntryOptions{Domain: sweepIssues})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range said[[]map[string]any](t, entries.Answer) {
		p.entry = textOf(entry["entry_id"])
	}
	if p.entry == "" {
		t.Fatalf("the pretend home has no %s set up", sweepIssues)
	}

	// a flow of each kind, left at its first question
	flow, err := api.Config.PostConfigConfigEntriesFlow(ctx, raw(t, map[string]any{"handler": "derivative"}))
	if err != nil {
		t.Fatal(err)
	}
	p.flow = flowID(t, flow.Answer)
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigConfigEntriesFlowByFlowId(after, p.flow) })

	options, err := api.Config.PostConfigConfigEntriesOptionsFlow(ctx, raw(t, map[string]any{"handler": p.entry}))
	if err != nil {
		t.Fatal(err)
	}
	p.options = flowID(t, options.Answer)
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigConfigEntriesOptionsFlowByFlowId(after, p.options) })

	subentry, err := api.Config.PostConfigConfigEntriesSubentriesFlow(ctx, raw(t, map[string]any{"handler": []string{p.entry, "entity"}}))
	if err != nil {
		t.Fatal(err)
	}
	p.subentry = flowID(t, subentry.Answer)
	t.Cleanup(func() { _, _ = api.Config.DeleteConfigConfigEntriesSubentriesFlowByFlowId(after, p.subentry) })

	repair, err := api.Repairs.PostRepairsIssuesFix(ctx, raw(t, map[string]any{"handler": sweepIssues, "issue_id": sweepIssue}))
	if err != nil {
		t.Fatal(err)
	}
	p.repair = flowID(t, repair.Answer)
	t.Cleanup(func() { _, _ = api.Repairs.DeleteRepairsIssuesFixByFlowId(after, p.repair) })

	p.login = startLogin(ctx, t, api)
	t.Cleanup(func() { _, _ = api.Auth.DeleteAuthLoginFlowByFlowId(after, p.login) })

	// an integration that hands out diagnostics of its entry, and of a device of its own when there is one that does
	handlers, err := ha.Diagnostics.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all, err := api.Config.GetConfigConfigEntriesEntry(ctx)
	if err != nil {
		t.Fatal(err)
	}
	devices, err := ha.ConfigDeviceRegistry.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range said[[]map[string]any](t, all.Answer) {
		for _, handler := range handlers.Answer {
			if handler.Domain != textOf(entry["domain"]) || !handler.Handlers.ConfigEntry {
				continue
			}

			device := ""
			for _, d := range devices.Answer {
				if handler.Handlers.Device && slices.Contains(d.ConfigEntries, homeassistant.ConfigEntryID(textOf(entry["entry_id"]))) {
					device = string(d.Id)
				}
			}
			if p.diagnosed == "" || p.diagnosedDevice == "" && device != "" {
				p.diagnosed, p.diagnosedEntry, p.diagnosedDevice = handler.Domain, textOf(entry["entry_id"]), device
			}
		}
	}
	if p.diagnosed == "" {
		t.Fatal("no integration the pretend home has set up hands out diagnostics")
	}

	// something on the shopping list
	item, err := api.ShoppingList.PostShoppingListItem(ctx, homeassistantweb.PostShoppingListItemRequest{Name: webItem})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = api.ShoppingList.PostShoppingListItemByItemId(after, textOf(said[map[string]any](t, item.Answer)["id"]), raw(t, map[string]any{"complete": true}))
		_, _ = api.ShoppingList.PostShoppingListClearCompleted(after)
	})

	// a picture, uploaded
	png, err := base64.StdEncoding.DecodeString(onePixel)
	if err != nil {
		t.Fatal(err)
	}
	form, contentType := upload(t, "suite-web.png", "image/png", png)
	picture, err := api.Image.PostImageUpload(ctx, form, contentType)
	if err != nil {
		t.Fatal(err)
	}
	p.picture = textOf(said[map[string]any](t, picture.Answer)["id"])
	t.Cleanup(func() { _, _ = ha.Image.Delete(after, homeassistant.ImageDeleteFields{ImageId: p.picture}) })

	// a sentence, spoken
	spoken, err := api.TtsGetUrl.PostTtsGetUrl(ctx, raw(t, map[string]any{"engine_id": "tts.demo_tts", "message": "the suite says hello"}))
	if err != nil {
		t.Fatal(err)
	}
	p.spoken = path.Base(textOf(said[map[string]any](t, spoken.Answer)["path"]))

	p.backup, p.local = backedUp(t, ha), localBackups(t, ha)

	return p
}

// backedUp is the id of the suite's backup, made when there is none yet. It is left for the next run: making one takes a while.
// localBackups is where the Home Assistant keeps backups on its own disk, which its name says only once it is known whether the Supervisor runs it.
func localBackups(t *testing.T, ha *homeassistantclient.Client) string {
	t.Helper()

	local, err := testenv.LocalBackups(t.Context(), ha)
	if err != nil {
		t.Fatal(err)
	}

	return local
}

func backedUp(t *testing.T, ha *homeassistantclient.Client) string {
	t.Helper()

	ctx := t.Context()
	find := func() string {
		info, err := ha.Backup.Info(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, backup := range info.Answer.Backups {
			if backup.Name == webBackup {
				return backup.BackupId
			}
		}

		return ""
	}

	if id := find(); id != "" {
		return id
	}
	if _, err := ha.Backup.Generate(ctx, homeassistant.BackupGenerateFields{AgentIds: []string{localBackups(t, ha)}, Name: client.NullableOf(webBackup), IncludeHomeassistant: new(true), IncludeDatabase: new(false)}); err != nil {
		t.Fatal(err)
	}
	for range 120 {
		if id := find(); id != "" {
			return id
		}
		time.Sleep(time.Second)
	}
	t.Fatal("the backup asked for was not made in two minutes")

	return ""
}

// webFixtures are what the pretend home has for the sweep to ask about, by the part of an address that names it.
func webFixtures(p webPlanted) sweep.Fixtures {
	return sweep.Fixtures{Path: map[string]string{
		"states/entity_id":              "light.kitchen_lights",
		"calendars/entity_id":           "calendar.calendar_1",
		"camera_proxy/entity_id":        "camera.demo_camera",
		"camera_proxy_stream/entity_id": "camera.demo_camera",
		"image_proxy/entity_id":         "image.qr_code",
		"image_proxy_stream/entity_id":  "image.qr_code",
		"media_player_proxy/entity_id":  "media_player.living_room",
		"stt/provider":                  "stt.demo_stt",

		"automation/config/config_key": webAutomation,
		"script/config/config_key":     webScript,
		"scene/config/config_key":      webScene,

		"config_entries/flow/flow_id": p.flow,
		"options/flow/flow_id":        p.options,
		"subentries/flow/flow_id":     p.subentry,
		"fix/flow_id":                 p.repair,
		"login_flow/flow_id":          p.login,

		"download/backup_id": p.backup,
		"serve/image_id":     p.picture,
		"tts_proxy/token":    p.spoken,
		"period/datetime":    time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		"logbook/datetime":   time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
	}}
}

// webSweepCases are the addresses that cannot simply answer, and why.
func webSweepCases(p webPlanted) map[string]sweep.Case {
	onboarded := "the pretend home has an owner, and this is asked only while it has none"
	movedSprites := "OpenStreetMap moved its map icons to sprites/base, so the sprites/{set}/sprites address Home Assistant asks it for finds nothing"

	cases := map[string]sweep.Case{
		"GetCalendarsByEntityId":      {Options: map[string]any{"Start": time.Now().AddDate(0, 0, -1).UTC().Format(time.RFC3339), "End": time.Now().AddDate(0, 0, 7).UTC().Format(time.RFC3339)}},
		"GetHistoryPeriod":            {Options: map[string]any{"FilterEntityId": "light.kitchen_lights"}},
		"GetHistoryPeriodByDatetime":  {Options: map[string]any{"FilterEntityId": "light.kitchen_lights"}},
		"GetBackupDownloadByBackupId": {Options: map[string]any{"AgentId": p.local}},

		"GetDiagnosticsByDTypeByDId":       {Path: map[string]string{"d_type": "config_entry", "d_id": p.diagnosedEntry}},
		"GetImageServeByImageIdByFilename": {Path: map[string]string{"filename": "original"}},

		// pictures, map tiles, fonts and sprites are fetched from the internet when first asked for, so the suite needs a way out to it
		"GetBrandsIntegrationByDomainByImage":     {Path: map[string]string{"domain": "demo", "image": "icon.png"}},
		"GetBrandsMarketplaceByDomainByImage":     {Path: map[string]string{"domain": "demo", "image": "icon.png"}},
		"GetBrandsHardwareByCategoryByImage":      {Status: 404, Path: map[string]string{"category": "boards", "image": "suite-none.png"}, Why: "which pictures of hardware there are is listed nowhere, and this is not one"},
		"GetMapTilesRasterByZByXByYPng":           {Path: map[string]string{"z": "0", "x": "0", "y": "0"}},
		"GetMapTilesVectorByZByXByYMvt":           {Path: map[string]string{"z": "0", "x": "0", "y": "0"}},
		"GetMapTilesFontsByFontstackByGlyphRange": {Path: map[string]string{"fontstack": "noto_sans_regular", "glyph_range": "0-255.pbf"}},
		"GetMapTilesSpritesBySpriteSetByNameJson": {Path: map[string]string{"sprite_set": "basics", "name": "sprites"}, Status: 502, Sometimes: true, Why: movedSprites},
		"GetMapTilesSpritesBySpriteSetByNamePng":  {Path: map[string]string{"sprite_set": "basics", "name": "sprites"}, Status: 502, Sometimes: true, Why: movedSprites},

		"GetOnboardingBackupInfo":       {Status: 401, Why: onboarded},
		"GetOnboardingCloudStatus":      {Status: 401, Why: onboarded},
		"GetOnboardingInstallationType": {Status: 401, Why: onboarded},

		"GetCoreHttpConfig":                              {Status: 404, Why: "answered only to the Supervisor, over a socket of its own"},
		"GetWebsocket":                                   {Status: 400, Why: "the socket itself, which is dialled and not asked"},
		"GetAuthLoginFlowByFlowId":                       {Status: 500, Why: "Home Assistant means to refuse this and fails instead: its function does not take the flow's id"},
		"GetWebhookByWebhookId":                          {Path: map[string]string{"webhook_id": "suite-none"}, Empty: "a webhook nothing listens on is answered as one that does, so that which there are cannot be found by asking"},
		"GetAssistSatelliteConnectionTestByConnectionId": {Status: 404, Path: map[string]string{"connection_id": "suite-none"}, Why: "the pretend home has no voice satellite to test the way to"},
		"GetMediaPlayerProxyByEntityIdBrowseMediaByMediaContentTypeByMediaContentId": {Status: 404, Path: map[string]string{"media_content_type": "app", "media_content_id": "suite-none"}, Why: "the pretend players have nothing to browse"},

		// the rest of a path goes out with its slashes as they are
		"GetWellKnownOauthProtectedResourceByResourcePath": {Path: map[string]string{"resource_path": "api/states"}},
	}

	for name, why := range webSkipped {
		cases[name] = sweep.Case{Skip: why}
	}

	// the diagnostics of one device, when an integration that is set up hands them out
	cases["GetDiagnosticsByDTypeByDIdBySubTypeBySubId"] = sweep.Case{Path: map[string]string{"d_type": "config_entry", "d_id": p.diagnosedEntry, "sub_type": "device", "sub_id": p.diagnosedDevice}}
	if p.diagnosedDevice == "" {
		cases["GetDiagnosticsByDTypeByDIdBySubTypeBySubId"] = sweep.Case{Status: 404, Path: map[string]string{"d_type": "config_entry", "d_id": p.diagnosedEntry, "sub_type": "device", "sub_id": "suite-none"}, Why: "no integration the pretend home has set up hands out the diagnostics of a device"}
	}

	for _, name := range []string{"GetHlsByTokenInitMp4", "GetHlsByTokenMasterPlaylistM3u8", "GetHlsByTokenPlaylistM3u8", "GetHlsByTokenSegmentBySequenceM4s", "GetHlsByTokenSegmentBySequenceByPartNumM4s"} {
		cases[name] = sweep.Case{Status: 404, Path: map[string]string{"token": "suite-none", "sequence": "0", "part_num": "0"}, Why: "the pretend camera has no stream to start, so there is none to ask for a part of"}
	}

	return cases
}
