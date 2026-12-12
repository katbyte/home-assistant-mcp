package testenv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/pandorest/shapes"
	"github.com/katbyte/pandorest/client"
)

// EnvWebAnswers names the file the shape of every answer of the web API is merged into, api-defs/homeassistantweb-answers-<release>.json:
// make answers sets it. The addresses an answer is filed under are read from the document beside it. Unset, nothing is noted.
const EnvWebAnswers = "HOME_ASSISTANT_TEST_WEB_ANSWERS"

// Web is a new client of the Home Assistant's web API, which notes what every address answers when that was asked for.
func (e *Env) Web(opts ...client.Option) (*homeassistantwebclient.Client, error) {
	if e.webAnswers != "" {
		addresses, err := addresses(strings.Replace(e.webAnswers, "-answers-", "-openapi-", 1))
		if err != nil {
			return nil, err
		}
		opts = append(opts, client.WithTransport(noting{http.DefaultTransport, addresses, e}))
	}

	return homeassistantwebclient.New(e.Server, e.Token, opts...)
}

// addresses are the addresses the web API's document declares, as it writes them: /api/states/{entity_id}.
func addresses(document string) ([]string, error) {
	data, err := os.ReadFile(filepath.Clean(document))
	if err != nil {
		return nil, fmt.Errorf("the web API's answers are filed by the addresses in its document, which make spec writes: %w", err)
	}

	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", document, err)
	}

	out := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		out = append(out, path)
	}

	return out, nil
}

// Address is the declared address a path was asked at, the one with the most parts written out when several fit, and "" when none does.
// The last part of an address stands for the rest of a path when it is a name in braces, as a file's path under a folder is.
func Address(addresses []string, path string) string {
	asked := strings.Split(strings.Trim(path, "/"), "/")

	best, written := "", -1
	for _, address := range addresses {
		parts := strings.Split(strings.Trim(address, "/"), "/")
		if len(parts) > len(asked) || len(parts) < len(asked) && !inBraces.MatchString(parts[len(parts)-1]) {
			continue
		}

		fits, literal := true, 0
		for i, part := range parts {
			switch {
			case part == asked[i]:
				literal++
			case !fitsPart(part, asked[i]):
				fits = false
			}
		}
		// one that fits part for part beats one whose last part took the rest
		if len(parts) == len(asked) {
			literal += len(parts)
		}
		if fits && literal > written {
			best, written = address, literal
		}
	}

	return best
}

// inBraces matches a part of an address that is only a name in braces, which stands for whatever is asked there.
var inBraces = regexp.MustCompile(`^\{\w+\}$`)

// aName matches a name in braces within a part of an address.
var aName = regexp.MustCompile(`\{\w+\}`)

// fitsPart reports whether what was asked fits a part of an address that holds names in braces: {y}.png is fitted by 0.png.
func fitsPart(part, asked string) bool {
	if !aName.MatchString(part) {
		return false
	}

	var pattern strings.Builder
	rest := part
	for _, at := range aName.FindAllStringIndex(part, -1) {
		pattern.WriteString(regexp.QuoteMeta(part[len(part)-len(rest):at[0]]) + ".+")
		rest = part[at[1]:]
	}
	pattern.WriteString(regexp.QuoteMeta(rest))

	fits, err := regexp.MatchString("^"+pattern.String()+"$", asked)

	return err == nil && fits
}

// noting is a transport that notes the shape of every answer that went well, and of one that is not JSON only that it is not.
type noting struct {
	base      http.RoundTripper
	addresses []string
	env       *Env
}

func (n noting) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := n.base.RoundTrip(req)
	if err != nil || resp.StatusCode < 200 || resp.StatusCode > 299 || resp.Header.Get("Content-Type") == "" {
		return resp, err
	}

	address := Address(n.addresses, req.URL.Path)
	if address == "" {
		n.env.fail(fmt.Errorf("%s %s was answered, and is no address the web API's document declares", req.Method, req.URL.Path))

		return resp, nil
	}
	key := req.Method + " " + address

	// an answer that is not JSON is noted as a file, whatever is in it, and is left unread: it may never end
	if !strings.Contains(resp.Header.Get("Content-Type"), "json") {
		n.env.noteFile(key)

		return resp, nil
	}

	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))

	if len(bytes.TrimSpace(body)) > 0 {
		n.env.noteWeb(key, body)
	}

	return resp, nil
}

// noteFile notes that an address of the web API answered something that is not JSON.
func (e *Env) noteFile(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.webSeen[key] = shapes.Merge(e.webSeen[key], &shapes.Shape{Kinds: []string{shapes.NotJSON}})
}

// fail keeps a reason what was seen this run is not to be saved.
func (e *Env) fail(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.failed = errors.Join(e.failed, err)
}

// noteWeb merges the shape of one answer of the web API into what has been seen.
func (e *Env) noteWeb(key string, answer json.RawMessage) {
	seen, err := shapes.Of(key, answer)
	if err != nil {
		e.fail(err)

		return
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	e.webSeen[key] = shapes.Merge(e.webSeen[key], seen)
}
