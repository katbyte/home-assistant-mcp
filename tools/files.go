package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v3"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/pandorest/client"
)

// The files in the configuration folder, as configuration.yaml, read and changed through the File editor app, as its page in the sidebar does:
// Home Assistant offers no other way to them. Only YAML files are, never secrets.yaml or what Home Assistant keeps for itself.

const (
	// fileEditorSlug is Home Assistant's own File editor app; one from another store ends the same way
	fileEditorSlug = "core_configurator"
	// configFolder is where the File editor finds the configuration folder
	configFolder = "/homeassistant"
	// pagesPath is where Home Assistant serves an app's page, and pageCookie the cookie a session for one goes in
	pagesPath  = "/api/hassio_ingress/"
	pageCookie = "ingress_session"
	// hiddenMark is what a credential in a file is shown as
	hiddenMark = "<hidden>"
	// fileLargest is the largest file the tools read
	fileLargest = 1 << 20
	// diffContext is how many lines that did not change a diff shows each side of those that did
	diffContext = 2
)

var errNoFileEditor = errors.New("this Home Assistant has no Supervisor, so it runs no File editor app to reach its files through: that comes with Home Assistant OS")

// fileEditor is the File editor app, which the file tools reach the configuration folder through, refused when it is not installed or started.
func (r *registry) fileEditor(ctx context.Context) (*appInfo, error) {
	var installed struct {
		Addons []appInfo `json:"addons"`
	}
	if err := r.supervisor(ctx, "get", "/addons", nil, appRunWait, &installed); errors.Is(err, errNoSupervisor) {
		return nil, errNoFileEditor
	} else if err != nil {
		return nil, fmt.Errorf("reading the apps: %w", err)
	}

	// Home Assistant's own over one of its kind from another store
	var found *appInfo
	for i, a := range installed.Addons {
		if a.Slug == fileEditorSlug || (strings.HasSuffix(a.Slug, "_configurator") && found == nil) {
			found = &installed.Addons[i]
		}
	}

	switch {
	case found == nil:
		return nil, fmt.Errorf("the File editor app is not installed, and the file tools read and change files through it: app_install %s installs it", fileEditorSlug)
	case found.State != "started":
		return nil, fmt.Errorf("the File editor app (%s) is %s, and the file tools read and change files through it: app_start %s starts it", found.Slug, stateSaid(found.State), found.Slug)
	}

	return found, nil
}

// page is an app's page, reached through Home Assistant as the sidebar reaches it: the token Home Assistant serves it under, and a session.
type page struct {
	r              *registry
	token, session string
}

// openPage opens an app's page.
func (r *registry) openPage(ctx context.Context, slug string) (*page, error) {
	info, err := r.ha.SupervisorIngress.Info(ctx, homeassistant.SupervisorIngressInfoFields{Slug: slug})
	if err != nil {
		return nil, fmt.Errorf("finding the page of the app %s: %w", slug, err)
	}
	if !info.Answered() {
		return nil, fmt.Errorf("the app %s has no page", slug)
	}
	token, _, _ := strings.Cut(strings.TrimPrefix(info.IngressUrl, pagesPath), "/")
	if !strings.HasPrefix(info.IngressUrl, pagesPath) || token == "" {
		return nil, fmt.Errorf("the page of the app %s is at %q, not where Home Assistant serves apps' pages", slug, info.IngressUrl)
	}

	got, err := r.ha.SupervisorIngress.Session(ctx, homeassistant.SupervisorIngressSessionFields{Slug: slug})
	if err != nil {
		return nil, fmt.Errorf("opening the page of the app %s: %w", slug, err)
	}
	if !got.Answered() || got.Session == "" {
		return nil, fmt.Errorf("no session came from Home Assistant for the page of the app %s", slug)
	}

	return &page{r: r, token: token, session: got.Session}, nil
}

// pageAsk is the query a page is asked with, and the session it takes as a cookie.
type pageAsk struct {
	query   url.Values
	session string
}

func (a pageAsk) ToQuery() *client.QueryParams {
	q := &client.QueryParams{}
	for k, vs := range a.query {
		for _, v := range vs {
			q.Append(k, v)
		}
	}

	return q
}

func (a pageAsk) ToHeaders() *client.Headers {
	h := &client.Headers{}
	h.Append("Cookie", pageCookie+"="+a.session)

	return h
}

// ask asks the page at an address below it, with a query or a form, and answers what it said. The page is sent its session alone: Home
// Assistant hands an app every header it is sent, and the token is for Home Assistant.
func (p *page) ask(ctx context.Context, method, address string, query, form url.Values) ([]byte, error) {
	operation := "GetHassioIngressByTokenByPath"
	if method == http.MethodPost {
		operation = "PostHassioIngressByTokenByPath"
	}
	req, err := p.r.web.Client.NewRequest(ctx, client.RequestOptions{HTTPMethod: method, Path: pagesPath + url.PathEscape(p.token) + "/" + address, Accept: "application/octet-stream", ExpectedStatusCodes: []int{http.StatusOK}, Operation: operation, OptionsObject: pageAsk{query: query, session: p.session}, StreamResponse: true})
	if err != nil {
		return nil, err
	}
	req.Header.Del("Authorization")

	if form != nil {
		if err := req.SetBody(strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"); err != nil {
			return nil, err
		}
	}

	resp, err := req.Execute(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, fileLargest+1))
	if err != nil {
		return nil, err
	}
	if len(body) > fileLargest {
		return nil, fmt.Errorf("the File editor answered more than %d KiB, more than the file tools read", fileLargest>>10)
	}

	return body, nil
}

// fileEntry is a file or folder as the File editor lists a folder.
type fileEntry struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Size     int64   `json:"size"`
	Modified float64 `json:"modified"`
}

// list is what a folder below the configuration folder holds, and whether there is such a folder.
func (p *page) list(ctx context.Context, folder string) ([]fileEntry, bool, error) {
	body, err := p.ask(ctx, http.MethodGet, "api/listdir", url.Values{"path": {path.Join(configFolder, folder)}}, nil)
	if err != nil {
		return nil, false, fmt.Errorf("listing %s: %w", cmp.Or(folder, "the configuration folder"), err)
	}
	// it answers nothing for a folder that is not there
	if strings.TrimSpace(string(body)) == "" {
		return nil, false, nil
	}

	var listed struct {
		Content []fileEntry `json:"content"`
		Error   *string     `json:"error"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return nil, false, fmt.Errorf("listing %s, the File editor answered what is not a list: %w", cmp.Or(folder, "the configuration folder"), err)
	}
	if listed.Error != nil {
		return nil, false, fmt.Errorf("listing %s: %s", cmp.Or(folder, "the configuration folder"), *listed.Error)
	}

	return listed.Content, true, nil
}

// fileRead is a file as it is, and when it was last changed; found is false when there is no such file.
type fileRead struct {
	found    bool
	text     string
	size     int64
	modified time.Time
}

// read reads a file in the configuration folder.
func (p *page) read(ctx context.Context, file string) (fileRead, error) {
	folder, name := path.Split(file)
	entries, ok, err := p.list(ctx, folder)
	if err != nil || !ok {
		return fileRead{}, err
	}
	at := slices.IndexFunc(entries, func(e fileEntry) bool { return e.Name == name && e.Type == "file" })
	if at < 0 {
		return fileRead{}, nil
	}
	if entries[at].Size > fileLargest {
		return fileRead{}, fmt.Errorf("%s is %d KiB, more than the %d KiB the file tools read", file, entries[at].Size>>10, fileLargest>>10)
	}

	body, err := p.ask(ctx, http.MethodGet, "api/file", url.Values{"filename": {path.Join(configFolder, file)}}, nil)
	if err != nil {
		return fileRead{}, fmt.Errorf("reading %s: %w", file, err)
	}
	if !utf8.Valid(body) {
		return fileRead{}, fmt.Errorf("%s is not text", file)
	}
	// it answers a file it cannot read with why, as if that were the file
	if int64(len(body)) != entries[at].Size {
		return fileRead{}, fmt.Errorf("reading %s, the File editor answered %d bytes of a file of %d: %s", file, len(body), entries[at].Size, firstLine(string(body)))
	}

	sec, frac := int64(entries[at].Modified), entries[at].Modified-float64(int64(entries[at].Modified))

	return fileRead{found: true, text: string(body), size: entries[at].Size, modified: time.Unix(sec, int64(frac*1e9)).UTC()}, nil
}

// save writes a file in the configuration folder, made when it is not there.
func (p *page) save(ctx context.Context, file, text string) error {
	return p.post(ctx, "api/save", "saving "+file, url.Values{"filename": {path.Join(configFolder, file)}, "text": {text}})
}

// remove removes a file in the configuration folder.
func (p *page) remove(ctx context.Context, file string) error {
	return p.post(ctx, "api/delete", "removing "+file, url.Values{"path": {path.Join(configFolder, file)}})
}

// post sends the File editor a form, which it answers saying whether it did what was asked.
func (p *page) post(ctx context.Context, address, doing string, form url.Values) error {
	body, err := p.ask(ctx, http.MethodPost, address, nil, form)
	if err != nil {
		return fmt.Errorf("%s: %w", doing, err)
	}
	var said struct {
		Error   bool   `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &said); err != nil {
		return fmt.Errorf("%s, the File editor answered %s", doing, firstLine(string(body)))
	}
	if said.Error {
		return fmt.Errorf("%s: %s", doing, cmp.Or(said.Message, "the File editor says it failed"))
	}

	return nil
}

// firstLine is the first line of a text.
func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")

	return line
}

// filePath is a file asked for, as a path from the configuration folder, refused when it is not one the file tools read and change.
func filePath(asked string) (string, error) {
	switch file := path.Clean(strings.TrimSpace(asked)); {
	case asked == "":
		return "", errors.New("name a file in the configuration folder, as configuration.yaml")
	case path.IsAbs(file) || file == ".." || strings.HasPrefix(file, "../"):
		return "", fmt.Errorf("%s is not in the configuration folder: name it from there, as packages/lights.yaml", asked)
	case slices.ContainsFunc(strings.Split(file, "/"), func(part string) bool { return strings.HasPrefix(part, ".") }):
		return "", fmt.Errorf("%s is in a hidden folder or is a hidden file, where Home Assistant keeps what is its own, such as its logins: the file tools leave those alone", asked)
	case path.Base(file) == "secrets.yaml":
		return "", fmt.Errorf("%s holds passwords and keys, which the file tools never read or change: change it in the File editor app itself", asked)
	case path.Ext(file) != ".yaml" && path.Ext(file) != ".yml":
		return "", fmt.Errorf("%s is not a YAML file, and the file tools read and change only those", asked)
	default:
		return file, nil
	}
}

// filePage opens the File editor's page.
func (r *registry) filePage(ctx context.Context) (*page, error) {
	editor, err := r.fileEditor(ctx)
	if err != nil {
		return nil, err
	}

	return r.openPage(ctx, editor.Slug)
}

// notThere is the refusal of a file that is not there, naming the YAML files beside it.
func (p *page) notThere(ctx context.Context, file string) error {
	folder := path.Dir(file)
	entries, ok, err := p.list(ctx, strings.TrimPrefix(folder, "."))
	switch {
	case err != nil:
		return err
	case !ok:
		return fmt.Errorf("there is no folder %s in the configuration folder", folder)
	}

	var yamls []string
	for _, e := range entries {
		if _, err := filePath(path.Join(folder, e.Name)); e.Type == "file" && err == nil {
			yamls = append(yamls, e.Name)
		}
	}
	where := "the configuration folder"
	if folder != "." {
		where = folder
	}
	if len(yamls) == 0 {
		return fmt.Errorf("there is no %s in the configuration folder, and %s holds no YAML file the file tools read", file, where)
	}

	return fmt.Errorf("there is no %s in the configuration folder; %s holds %s", file, where, joined(yamls))
}

// credential is a key whose value is a credential: a password, token, secret or key, alone or at the end of a longer name, or a code.
var credential = regexp.MustCompile(`(?i)^((.*[_-])?(password|passwd|passphrase|passcode|token|secret|key|apikey|psk|credentials?)|code|pin_code|webhook_id)$`)

// keyLine is a line that sets a key: its indent, the key, and the value after it.
var keyLine = regexp.MustCompile(`^(\s*(?:-\s+)?)(["']?)([A-Za-z0-9_.-]+)(["']?)(\s*:[ \t]+)(.*?)([ \t]*)$`)

// blockStart is a value that starts a block of lines below it.
var blockStart = regexp.MustCompile(`^[|>][-+0-9]*(\s+#.*)?$`)

// hide is a file's text with the value of each key that names a credential shown as <hidden>, and those values in order. A value that names
// one kept elsewhere, as !secret wifi_password, is shown.
func hide(text string) (shown string, hidden []string) {
	lines := strings.SplitAfter(text, "\n")
	var b strings.Builder
	block := -1
	for _, line := range lines {
		body, end := cutEnd(line)
		indent := len(body) - len(strings.TrimLeft(body, " \t"))

		// a line of a block under a credential, until the indent comes back
		if block >= 0 {
			if strings.TrimSpace(body) == "" {
				b.WriteString(line)

				continue
			}
			if indent > block {
				hidden = append(hidden, body[indent:])
				b.WriteString(body[:indent] + hiddenMark + end)

				continue
			}
			block = -1
		}

		m := keyLine.FindStringSubmatch(body)
		if len(m) == 0 || !credential.MatchString(m[3]) || m[6] == "" || strings.HasPrefix(m[6], "!") || strings.HasPrefix(m[6], "#") {
			b.WriteString(line)

			continue
		}
		if blockStart.MatchString(m[6]) {
			block = indent
			b.WriteString(line)

			continue
		}
		hidden = append(hidden, m[6])
		b.WriteString(m[1] + m[2] + m[3] + m[4] + m[5] + hiddenMark + m[7] + end)
	}

	return b.String(), hidden
}

// cutEnd is a line and the end it has, \n or \r\n or none.
func cutEnd(line string) (body, end string) {
	if b, ok := strings.CutSuffix(line, "\r\n"); ok {
		return b, "\r\n"
	}
	if b, ok := strings.CutSuffix(line, "\n"); ok {
		return b, "\n"
	}

	return line, ""
}

// fillHidden puts values in place of each <hidden> in a text, in order.
func fillHidden(text string, values []string) string {
	var b strings.Builder
	for i := 0; ; i++ {
		before, after, found := strings.Cut(text, hiddenMark)
		b.WriteString(before)
		if !found {
			return b.String()
		}
		b.WriteString(values[i])
		text = after
	}
}

// edit is a change to a file as file_get shows it: find replaced by put, or with whole the file replaced by put.
type edit struct {
	file, find, put string
	whole           bool
}

// edited is a file's text after an edit of it as file_get shows it. Each hidden value keeps its place: the new text may drop every hidden
// value the old covers, or keep them all in their order, but not some, as it cannot be told which.
func edited(was fileRead, e edit) (string, error) {
	shown, values := hide(was.text)
	if len(values) == 0 && strings.Contains(e.put, hiddenMark) {
		return "", fmt.Errorf("the new text has %s in it, and %s has no hidden value to keep: write the value, or !secret and its name in secrets.yaml", hiddenMark, e.file)
	}
	if len(values) > 0 && strings.Count(shown, hiddenMark) != len(values) {
		return "", fmt.Errorf("%s has the words %s in it already, which file_get shows a hidden value as, so it cannot be told which is which: change it in the File editor app", e.file, hiddenMark)
	}

	start, end := 0, len(shown)
	if !e.whole {
		switch n := strings.Count(shown, e.find); {
		case e.find == "":
			return "", errors.New("old is empty: give the text to replace as file_get shows it, or text for the whole file")
		case n == 0:
			return "", fmt.Errorf("old is not in %s: give it as file_get shows it, spaces and line breaks too", e.file)
		case n > 1:
			return "", fmt.Errorf("old is in %s %d times: give more of the text around it, so it is found once", e.file, n)
		}
		start = strings.Index(shown, e.find)
		end = start + len(e.find)
	}
	if len(values) == 0 {
		return shown[:start] + e.put + shown[end:], nil
	}

	// an edit that starts or stops inside a hidden value cannot say what to keep of it
	for at := 0; ; {
		i := strings.Index(shown[at:], hiddenMark)
		if i < 0 {
			break
		}
		i += at
		if start > i && start < i+len(hiddenMark) || end > i && end < i+len(hiddenMark) {
			return "", fmt.Errorf("old starts or stops inside %s: give all of it or none", hiddenMark)
		}
		at = i + len(hiddenMark)
	}

	before, covered, kept := strings.Count(shown[:start], hiddenMark), strings.Count(shown[start:end], hiddenMark), strings.Count(e.put, hiddenMark)
	if kept != 0 && kept != covered {
		return "", fmt.Errorf("the new text keeps %d of the %d hidden values it replaces: keep all of them, in their order, or none", kept, covered)
	}

	keep := slices.Clone(values[:before])
	if kept > 0 {
		keep = append(keep, values[before:before+covered]...)
	}
	keep = append(keep, values[before+covered:]...)

	return fillHidden(shown[:start]+e.put+shown[end:], keep), nil
}

// yamlProblem is what is wrong with a text as YAML, or nil. Home Assistant's own words, as !include and !secret, are taken as any other.
func yamlProblem(text string) error {
	var doc yaml.Node

	return yaml.Unmarshal([]byte(text), &doc)
}

// diff is the lines that differ between two texts, with a few each side that do not: "-" before one taken out, "+" before one put in, and
// first where they start.
func diff(was, now string) []string {
	a, b := linesOfText(was), linesOfText(now)

	same := 0
	for same < len(a) && same < len(b) && a[same] == b[same] {
		same++
	}
	tail := 0
	for tail < len(a)-same && tail < len(b)-same && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	if same == len(a) && same == len(b) {
		return nil
	}

	from, to := max(0, same-diffContext), min(tail, diffContext)
	out := []string{fmt.Sprintf("@@ line %d @@", from+1)}
	write := func(mark string, lines []string) {
		for _, line := range lines {
			body, _ := cutEnd(line)
			out = append(out, mark+body)
		}
	}
	write(" ", a[from:same])
	write("-", a[same:len(a)-tail])
	write("+", b[same:len(b)-tail])
	write(" ", a[len(a)-tail:len(a)-tail+to])

	return out
}

// linesOfText is a text's lines, each with the end it has.
func linesOfText(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	return lines
}

// lineCount is how many lines a text has.
func lineCount(text string) int { return len(linesOfText(text)) }

// scrubbed is a text with the hidden values it quotes shown as <hidden>, the longest first so that one inside another goes whole.
func scrubbed(text string, values ...[]string) string {
	var all []string
	for _, v := range values {
		all = append(all, v...)
	}
	slices.SortFunc(all, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, v := range all {
		if v = strings.Trim(strings.TrimSpace(v), `"'`); len(v) >= 3 {
			text = strings.ReplaceAll(text, v, hiddenMark)
		}
	}

	return text
}

// fileThing is a file as its undo file keeps it.
type fileThing struct {
	Text string `json:"text"`
}

// the kind for a file in the configuration folder, by its path from there; an undo file holds it whole, credentials too, on this machine only
var _ = undoable(&undoKind{
	name: "file",
	read: func(ctx context.Context, r *registry, id string) (json.RawMessage, error) {
		p, err := r.filePage(ctx)
		if err != nil {
			return nil, err
		}
		got, err := p.read(ctx, id)
		if err != nil || !got.found {
			return nil, err
		}

		return json.Marshal(fileThing{Text: got.text})
	},
	put: func(ctx context.Context, r *registry, id string, was, _ json.RawMessage) error {
		p, err := r.filePage(ctx)
		if err != nil {
			return err
		}
		if was == nil {
			return p.remove(ctx, id)
		}
		thing, err := fromJSON[fileThing](was)
		if err != nil {
			return err
		}

		return p.save(ctx, id, thing.Text)
	},
})

func registerFileTools(r *registry) {
	type getIn struct {
		File string `json:"file" jsonschema:"the file, from the configuration folder: configuration.yaml, or packages/lights.yaml"`
	}
	type getOut struct {
		File     string `json:"file"`
		Text     string `json:"text"               jsonschema:"what the file holds, each credential shown as <hidden>; file_update takes a piece of it as it is here"`
		Hidden   int    `json:"hidden,omitempty"   jsonschema:"how many credentials are shown as <hidden>"`
		Lines    int    `json:"lines"`
		Modified string `json:"modified,omitempty" jsonschema:"when it was last changed"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "file_get",
		Description: "Read a YAML file in the configuration folder, as configuration.yaml, through the File editor app, which has to be installed and started. The value of a key that names a password, token, secret, key or code is shown as <hidden>; a !secret is shown. secrets.yaml, hidden folders and other kinds of file are refused. A file that is not there is refused naming the YAML files beside it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		file, err := filePath(in.File)
		if err != nil {
			return nil, getOut{}, err
		}
		p, err := r.filePage(ctx)
		if err != nil {
			return nil, getOut{}, err
		}
		got, err := p.read(ctx, file)
		if err != nil {
			return nil, getOut{}, err
		}
		if !got.found {
			return nil, getOut{}, p.notThere(ctx, file)
		}

		shown, hidden := hide(got.text)

		return nil, getOut{File: file, Text: shown, Hidden: len(hidden), Lines: lineCount(got.text), Modified: got.modified.Format(time.RFC3339)}, nil
	})

	type updateIn struct {
		File  string  `json:"file"            jsonschema:"the file, from the configuration folder: configuration.yaml, or packages/lights.yaml"`
		Old   string  `json:"old,omitempty"   jsonschema:"the text to replace, as file_get shows it, <hidden> and all; it must be in the file once"`
		New   *string `json:"new,omitempty"   jsonschema:"what to put in its place: empty to take it out. It may keep every <hidden> of old, in order, or none"`
		Text  *string `json:"text,omitempty"  jsonschema:"the whole file instead of old and new, which makes a file that is not there"`
		Force bool    `json:"force,omitempty" jsonschema:"keep a change Home Assistant warns of, such as setting up an integration before it is installed; one that makes the configuration invalid is put back all the same"`
		dryRunIn
	}
	type updateOut struct {
		Changed bool           `json:"changed"          jsonschema:"something was changed; with a dry run, something would be"`
		Changes []string       `json:"changes"`
		Diff    []string       `json:"diff,omitempty"   jsonschema:"the lines that changed, read back afterwards, with the line they start at first: - before one taken out, + before one put in, credentials shown as <hidden>"`
		Check   *configChecked `json:"check,omitempty"  jsonschema:"the configuration checked after the change; absent with a dry run"`
		Reload  bool           `json:"reload,omitempty" jsonschema:"Home Assistant goes on with what it read before until server_reload reloads the part, or server_restart"`
		undoOut
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "file_update",
		Description: "Change a YAML file in the configuration folder through the File editor app: old replaced by new, as file_get shows the file, or the whole of it by text, which also makes a new file. A credential shown as <hidden> keeps its value. The text has to be YAML, and the configuration is checked once it is saved: a change that makes it invalid is put back as it was, with why, and so is one Home Assistant warns of, unless force keeps it. Home Assistant reads the file again only at server_reload or server_restart.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, updateOut, error) {
		out := updateOut{Changes: []string{}}
		file, err := filePath(in.File)
		if err != nil {
			return nil, out, err
		}
		e := edit{file: file, find: in.Old}
		switch {
		case in.Text != nil && (in.Old != "" || in.New != nil):
			return nil, out, errors.New("give text for the whole file, or old and new, not both")
		case in.Text != nil:
			e.put, e.whole = *in.Text, true
		case in.New != nil:
			e.put = *in.New
		default:
			return nil, out, errors.New("give old and new, new empty to take old out, or text for the whole file")
		}

		p, err := r.filePage(ctx)
		if err != nil {
			return nil, out, err
		}
		was, err := p.read(ctx, file)
		if err != nil {
			return nil, out, err
		}
		if !was.found && !e.whole {
			return nil, out, p.notThere(ctx, file)
		}

		now, err := edited(was, e)
		if err != nil {
			return nil, out, err
		}
		if was.found && now == was.text {
			return nil, out, nil
		}
		if problem := yamlProblem(now); problem != nil {
			return nil, out, fmt.Errorf("the new %s is not YAML, so it was not saved: %s", file, scrubbed(problem.Error(), hiddenOf(was.text), hiddenOf(now)))
		}

		done := &changes{dry: in.DryRun}
		shownWas, _ := hide(was.text)
		shownNow, _ := hide(now)
		out.Changed, out.Diff = true, diff(shownWas, shownNow)
		said := fmt.Sprintf("made %s, %s", file, linesOf(lineCount(now)))
		if was.found {
			said = fmt.Sprintf("changed %s: %s", file, linesSaid(out.Diff))
		}
		if !done.did("%s", said) {
			out.Changes = done.list()

			return nil, out, nil
		}

		before, err := r.configCheck(ctx)
		if err != nil {
			return nil, out, err
		}
		if was.found {
			err = r.keep(ctx, "file", file, file)
		} else {
			r.made(ctx, "file", file, file)
		}
		if err != nil {
			return nil, out, err
		}
		if err := p.save(ctx, file, now); err != nil {
			return nil, out, err
		}

		back, err := p.read(ctx, file)
		switch {
		case err != nil:
			return nil, out, fmt.Errorf("%s was saved, and reading it back failed: %w", file, err)
		case !back.found || back.text != now:
			return nil, out, fmt.Errorf("%s was saved, and reads back as something else: file_get shows what it holds", file)
		}

		after, err := r.configCheck(ctx)
		if err != nil {
			return nil, out, fmt.Errorf("%s was saved, and checking the configuration after failed: %w", file, err)
		}
		hidden := append(hiddenOf(was.text), hiddenOf(now)...)
		after.Errors, after.Warnings, before.Warnings = scrubbed(after.Errors, hidden), scrubbed(after.Warnings, hidden), scrubbed(before.Warnings, hidden)
		if before.Valid && !after.Valid {
			return nil, out, r.putBack(ctx, p, file, was, "the change made the configuration invalid", after.Errors, "")
		}
		// Home Assistant starts with a warning, without the part it names: an integration misspelt, or a setting it does not take
		if added := newWarnings(before.Warnings, after.Warnings); len(added) > 0 && !in.Force {
			return nil, out, r.putBack(ctx, p, file, was, "Home Assistant warns of the change and would not set up what the warning names", strings.TrimSuffix(strings.Join(added, " "), "."), ". force keeps the change anyway")
		}

		shownBack, _ := hide(back.text)
		out.Changes, out.Diff, out.Check, out.Reload = done.list(), diff(shownWas, shownBack), &after, true

		return nil, out, nil
	})
}

// putBack puts a file back as it was before a change, because of what Home Assistant said of it, and answers why; then is said last, once it
// was put back.
func (*registry) putBack(ctx context.Context, p *page, file string, was fileRead, because, said, then string) error {
	var err error
	if was.found {
		err = p.save(ctx, file, was.text)
	} else {
		err = p.remove(ctx, file)
	}
	if err != nil {
		return fmt.Errorf("%s, and putting %s back as it was failed, so it holds the change: %w. Home Assistant says: %s", because, file, err, said)
	}

	return fmt.Errorf("%s, so %s was put back as it was: %s%s", because, file, said, then)
}

// lineNumber is a line a warning names, set aside when warnings are compared, as a change above a part moves it.
var lineNumber = regexp.MustCompile(`\bline \d+`)

// newWarnings are the warnings, one to a line as Home Assistant gives them, that after has and before did not, whatever line they name.
func newWarnings(before, after string) []string {
	had := map[string]int{}
	for w := range strings.SplitSeq(before, "\n") {
		had[lineNumber.ReplaceAllString(strings.TrimSpace(w), "line")]++
	}

	var added []string
	for w := range strings.SplitSeq(after, "\n") {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		if key := lineNumber.ReplaceAllString(w, "line"); had[key] > 0 {
			had[key]--

			continue
		}
		added = append(added, w)
	}

	return added
}

// hiddenOf is the credentials a text holds.
func hiddenOf(text string) []string {
	_, values := hide(text)

	return values
}

// linesSaid is how many lines a diff takes out and puts in, in words.
func linesSaid(d []string) string {
	out, in := 0, 0
	for _, line := range d[min(1, len(d)):] {
		switch {
		case strings.HasPrefix(line, "-"):
			out++
		case strings.HasPrefix(line, "+"):
			in++
		}
	}

	return fmt.Sprintf("%s taken out, %s put in", linesOf(out), linesOf(in))
}

// linesOf is a number of lines in words.
func linesOf(n int) string {
	if n == 1 {
		return "1 line"
	}

	return fmt.Sprintf("%d lines", n)
}
