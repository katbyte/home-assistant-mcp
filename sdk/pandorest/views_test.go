package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// viewBaseFile is the file every pretend checkout needs: the class every view is a kind of, which starts with no address.
const viewBaseFile = `
class HomeAssistantView:
    url: str | None = None
    name: str | None = None
    requires_auth = True
`

// hueViews is a view served by another web server than Home Assistant's, which the reader leaves out by its file.
const hueViews = `
from homeassistant.components.http import HomeAssistantView

class HueView(HomeAssistantView):
    url = "/api/{username}/lights"

    async def get(self, request, username):
        pass
`

// checkout is a pretend checkout of Home Assistant holding files, and with them what every checkout has: the class every view is a kind of,
// and the views the reader leaves out by name, so that it is not told its lists of them have gone stale.
func checkout(t *testing.T, files map[string]string) string {
	t.Helper()

	all := map[string]string{
		"homeassistant/components/http/__init__.py":        viewBaseFile,
		"homeassistant/components/media/__init__.py":       perSetupViews,
		"homeassistant/components/emulated_hue/hue_api.py": hueViews,
		"homeassistant/components/emulated_hue/upnp.py":    hueViews,
	}
	maps.Copy(all, files)

	return tree(t, all)
}

// every view the source cannot give an address for
const perSetupViews = `
from homeassistant.components.http import HomeAssistantView

class LocalMediaView(HomeAssistantView):
    def __init__(self, source):
        self.url = source
    async def get(self, request):
        pass

class RssView(LocalMediaView):
    pass

class PushBotView(LocalMediaView):
    pass
`

// said is each view as one line: its address, a star for one anyone may ask, and each verb with a star for administrators only and its
// body's fields in brackets.
func said(views []view) []string {
	out := make([]string, 0, len(views))
	for _, v := range views {
		words := []string{v.Path}
		if v.Open {
			words = append(words, "open")
		}
		for _, verb := range v.Verbs {
			word := verb.Verb
			if verb.Admin {
				word += "*"
			}
			if verb.Body {
				word += fmt.Sprintf("(%s)", strings.Join(needed(command{Fields: verb.Fields}), ","))
			}
			words = append(words, word)
		}
		out = append(out, strings.Join(words, " "))
	}

	return out
}

func TestAViewIsReadFromItsClassAndTheClassesItIsAKindOf(t *testing.T) {
	t.Parallel()

	views, err := readViews(checkout(t, map[string]string{
		"homeassistant/components/thing/const.py": `URL_THINGS = "/api/things"`,
		"homeassistant/components/thing/__init__.py": `
from homeassistant.components.http import HomeAssistantView
from .const import URL_THINGS

class ThingsView(HomeAssistantView):
    url = URL_THINGS
    name = "api:things"
    extra_urls = ["/api/things/all", url + "/{thing_id}"]

    async def get(self, request):
        pass

    @require_admin
    @RequestDataValidator(vol.Schema({vol.Required("name"): str, vol.Optional("size"): int}))
    async def post(self, request, data):
        pass

class _BaseFlowView(HomeAssistantView, Generic[T]):
    @RequestDataValidator(vol.Schema(dict))
    async def post(self, request, data, flow_id):
        pass

    async def delete(self, request, flow_id):
        pass

class ThingFlowView(_BaseFlowView[ThingFlow]):
    url = f"{URL_THINGS}/flow/{{flow_id}}"
    requires_auth = False

class NotAView:
    url = "/api/never"

    def get(self):
        pass
`,
		"homeassistant/components/config/view.py": `
from homeassistant.components.http import HomeAssistantView

class BaseEditConfigView[T](HomeAssistantView):
    def __init__(self, component, config_type, path):
        self.url = f"/api/config/{component}/{config_type}/{{config_key}}"

    @require_admin
    async def get(self, request, config_key):
        pass
`,
		"homeassistant/components/config/thing.py": `
from .view import BaseEditConfigView

THING_DOMAIN = "thing"

def async_setup(home):
    home.http.register_view(EditThingConfigView(THING_DOMAIN, "config", "things.yaml"))

class EditThingConfigView(BaseEditConfigView[dict]):
    pass
`,
	}))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		// given its address when it is made, from what it is made with
		"/api/config/thing/config/{config_key} get*",
		"/api/things get post*(name*,size)",
		// a second and a third address of the same view, one written as the first with more after it
		"/api/things/all get post*(name*,size)",
		// its verbs are its base's, whose body is a record of anything
		"/api/things/flow/{flow_id} open post() delete",
		"/api/things/{thing_id} get post*(name*,size)",
	}
	if got := said(views); !slices.Equal(got, want) {
		t.Errorf("read\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if views[1].Name != "api:things" || !strings.HasPrefix(views[1].Source, "homeassistant/components/thing/__init__.py:") {
		t.Errorf("the things view is named %q and declared at %s", views[1].Name, views[1].Source)
	}
}

// what is each verb of a view as one line: what it reads from the query, the body it takes, and what it answers.
func what(views []view) []string {
	var out []string
	for _, v := range views {
		for _, verb := range v.Verbs {
			line := []string{verb.Verb, v.Path, "query=" + strings.Join(verb.Query, ",")}
			if verb.Admin {
				line[0] += "*"
			}

			switch {
			case verb.JSONBody:
				line = append(line, "takes=json")
			case verb.Upload:
				line = append(line, "takes=upload")
			case verb.Form:
				line = append(line, "takes=form")
			case verb.Raw:
				line = append(line, "takes=raw")
			}
			for _, h := range verb.Headers {
				if h.Required {
					h.Name += "*"
				}
				line = append(line, "header="+h.Name)
			}

			if verb.JSON {
				line = append(line, "answers=json")
			}
			for _, status := range verb.Also {
				line = append(line, fmt.Sprintf("or=%d", status))
			}
			out = append(out, strings.Join(line, " "))
		}
	}

	return out
}

func TestWhatAVerbReadsAndAnswersIsReadFromItsFunctionAndTheOnesItCalls(t *testing.T) {
	t.Parallel()

	views, err := readViews(checkout(t, map[string]string{
		"homeassistant/components/thing/__init__.py": `
from homeassistant.components.http import HomeAssistantView

class _BaseView(HomeAssistantView):
    async def post(self, request):
        return await self._post_impl(request)

    async def _post_impl(self, request):
        data = await request.json()
        return self.json(self._prepare(data))

class ThingsView(_BaseView):
    url = "/api/things"

    async def get(self, request):
        """Not allowed."""
        raise HTTPMethodNotAllowed("GET", ["POST"])

    async def _post_impl(
        self, request
    ):
        if "dry_run" in request.query:
            return web.Response(text="not now", status=HTTPStatus.BAD_REQUEST)
        return await super()._post_impl(request)

def _said(request):
    return request.headers[istr("X-Thing-Content")].split(";"), request.headers.get("X-Thing-Hint"), request.headers.get("accept")

class ThingSoundView(HomeAssistantView):
    url = "/api/things/sound"

    async def post(self, request):
        said = _said(request)
        return self.json(await self.heard(said, request.content.iter_chunked(4096)))

class ThingHistoryView(HomeAssistantView):
    url = "/api/things/history"

    async def delete(self, request):
        """Never."""
        return web.Response(status=HTTPStatus.METHOD_NOT_ALLOWED)

    async def get(
        self, request
    ):
        query = request.query
        if not (wanted := query.get("filter")) or "skip" in query:
            return self.json_message("nothing asked for", HTTPStatus.BAD_REQUEST)
        return self.json([])

class ThingFileView(HomeAssistantView):
    url = "/api/things/file"

    async def get(self, request):
        if not self.allowed(request):
            return self.json_message("no", HTTPStatus.UNAUTHORIZED)
        if self.gone:
            raise HTTPMethodNotAllowed("GET", [])
        return web.FileResponse(self.path)

    async def post(self, request):
        reader = await request.multipart()
        return web.Response(status=HTTPStatus.OK)

    async def put(self, request):
        status = HTTPStatus.CREATED if self.new else HTTPStatus.OK
        return web.Response(body=json_bytes(self.all), content_type=CONTENT_TYPE_JSON, status=status)

    @require_admin
    async def _checked(self, request):
        data = await request.post()
        return self.json(data)

    async def patch(self, request):
        return await self._checked(request)
`,
	}))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		// a verb that only says it is not allowed, by raising that or answering it, is none; the one left is read through the function its base hands on to, and through the
		// one that replaces
		"post /api/things query=dry_run takes=json answers=json",
		// a file, though a refusal is JSON
		"get /api/things/file query=",
		"post /api/things/file query= takes=upload",
		// made or changed, by its status
		"put /api/things/file query= answers=json or=201",
		// a form, and for administrators only as the function it calls is
		"patch* /api/things/file query= takes=form answers=json",
		// the query under another name
		"get /api/things/history query=filter,skip answers=json",
		// the body as it comes, and the headers a function of the same file reads from the request it is handed
		"post /api/things/sound query= takes=raw header=X-Thing-Content* header=X-Thing-Hint answers=json",
	}
	if got := what(views); !slices.Equal(got, want) {
		t.Errorf("read\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestAViewServedByAnotherServerIsLeftOut(t *testing.T) {
	t.Parallel()

	views, err := readViews(checkout(t, map[string]string{
		"homeassistant/components/thing/__init__.py": `
from homeassistant.components.http import HomeAssistantView

class ThingView(HomeAssistantView):
    url = "/api/thing"

    async def get(self, request):
        pass
`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := said(views); !slices.Equal(got, []string{"/api/thing get"}) {
		t.Errorf("read %v, want the one view of Home Assistant's own server", got)
	}
}

func TestAViewWithNoAddressToReadStopsTheScanUnlessItIsNamedAsOne(t *testing.T) {
	t.Parallel()

	_, err := readViews(checkout(t, map[string]string{
		"homeassistant/components/odd/__init__.py": `
from homeassistant.components.http import HomeAssistantView

class OddView(HomeAssistantView):
    def __init__(self, where):
        self.url = where

    async def get(self, request):
        pass
`,
	}))
	if err == nil || !strings.Contains(err.Error(), "OddView answers 1 verbs at an address the source does not give") {
		t.Fatalf("the scan = %v, want it stopped naming the view", err)
	}

	// and a list of such views that names one the source no longer has is stale
	_, err = readViews(tree(t, map[string]string{
		"homeassistant/components/http/__init__.py": viewBaseFile,
		"homeassistant/components/thing/__init__.py": `
from homeassistant.components.http import HomeAssistantView

class ThingView(HomeAssistantView):
    url = "/api/thing"
`,
	}))
	if err == nil || !strings.Contains(err.Error(), "perSetup names LocalMediaView") {
		t.Fatalf("the scan = %v, want it stopped over a view that is gone", err)
	}
}

func TestASourceWithNoViewIsRefused(t *testing.T) {
	t.Parallel()

	if _, err := readViews(t.TempDir()); err == nil {
		t.Fatal("an empty folder was read as a checkout of Home Assistant")
	}
}
