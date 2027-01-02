package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/katbyte/go-kt/mcp/registry"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/katbyte/go-kt/settings"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	toolName = "home-assistant-mcp"
	// envPrefix starts every environment variable the tool reads: HOME_ASSISTANT_SERVER for --server
	envPrefix = "HOME_ASSISTANT"
)

// FlagData is every setting the tool takes. The command line fills what was typed, and load the rest from the environment and the settings file.
type FlagData struct {
	Server string
	Token  string
	// Plain is how far the token may cross the network as plain http: --allow-http and --allow-http-for, declared by go-kt
	Plain settings.PlainHTTP

	Undo     bool
	UndoDir  string
	TimeZone string

	// Tools is which tools a session gets and Serve is how the server is reached: the settings every server shares, declared by go-kt
	Tools registry.Selection
	Serve server.Options

	// flags holds every setting, and from says where one not typed comes from
	flags *pflag.FlagSet
	from  settings.From
}

func configureFlags(root *cobra.Command) *FlagData {
	pflags := root.PersistentFlags()
	f := &FlagData{Plain: settings.PlainHTTP{Server: "Home Assistant", Secret: "the token"}, Serve: server.Options{Name: toolName, EnvPrefix: envPrefix}, flags: pflags, from: settings.From{Prefix: envPrefix, File: "." + toolName}}

	pflags.StringVarP(&f.Server, "server", "s", "", "the Home Assistant's address as a browser takes it, e.g. https://homeassistant.local:8123")
	pflags.StringVarP(&f.Token, "token", "t", "", "a long-lived access token, made on the Security page of a Home Assistant user's profile (consider exporting to HOME_ASSISTANT_TOKEN instead)")
	settings.PlainHTTPFlags(pflags, &f.Plain)

	pflags.BoolVar(&f.Undo, "undo", false, "have each change keep what it changed in a file first and answer the file, which the undo tool takes to put it back; needs --enable-write")
	pflags.StringVar(&f.UndoDir, "undo-dir", "", "where the undo files are kept (default ~/.local/state/home-assistant-mcp/undos)")
	pflags.StringVar(&f.TimeZone, "time-zone", "", "the time zone answers give their times in, as America/Vancouver or UTC (default the home's own)")

	registry.Flags(pflags, &f.Tools, "groups of tools to register: all, "+strings.Join(tools.ToolsetOrder, ", ")+" (core and audit by default; core is always included; all leaves out service_call and backup_restore, which actions and backups add), or a resource family like device")
	server.Flags(pflags, &f.Serve)
	settings.Flags(pflags, f.from)

	return f
}

// load fills every setting not typed on the command line from the environment, or else from the settings file. A command that reads a setting
// calls it first; one that reads none, as version, still runs beside a settings file that is wrong. A setting that is wrong is said alone, with no
// list of every flag after it.
func (f *FlagData) load(cmd *cobra.Command) error {
	if err := settings.Load(f.flags, f.from); err != nil {
		cmd.SilenceUsage = true

		return err
	}

	return nil
}

// connection fills the settings, and refuses a command that talks to a Home Assistant without an address and a token, or with plain http
// settings that contradict each other, before anything is dialled.
func (f *FlagData) connection(cmd *cobra.Command) error {
	if err := f.load(cmd); err != nil {
		return err
	}
	if err := f.Plain.Check(f.from); err != nil {
		return err
	}

	switch {
	case f.Server == "":
		return errors.New("no Home Assistant to reach: give --server (HOME_ASSISTANT_SERVER), as https://homeassistant.local:8123")
	case f.Token == "":
		return errors.New("no token to sign in with: give --token (HOME_ASSISTANT_TOKEN), a long-lived access token from a Home Assistant user's profile")
	}

	return nil
}

// NewConn is a connection to the configured Home Assistant. Nothing is dialled until it is first called on. Without --enable-write the
// connection itself refuses every command that changes something, whatever tool asked for it.
func (f *FlagData) NewConn() (*homeassistantws.Conn, error) {
	var opts []homeassistantws.Option
	if !f.Tools.EnableWrite {
		opts = append(opts, homeassistantws.ReadsOnly(homeassistant.IsRead))
	}
	if f.Plain.Allow {
		opts = append(opts, homeassistantws.WithPlainHTTP())
	}
	if len(f.Plain.For) > 0 {
		opts = append(opts, homeassistantws.WithPlainHTTPFor(f.Plain.For...))
	}

	conn, err := homeassistantws.New(f.Server, f.Token, opts...)

	return conn, f.plainSaid(err)
}

// NewWeb is a client of the configured Home Assistant's web API, which the tools use for what the socket cannot do, such as saving an
// automation. Like the connection, without --enable-write it refuses every request that changes something.
func (f *FlagData) NewWeb() (*homeassistantwebclient.Client, error) {
	var opts []homeassistantweb.Option
	if !f.Tools.EnableWrite {
		opts = append(opts, homeassistantweb.ReadsOnly(nil))
	}
	if f.Plain.Allow {
		opts = append(opts, homeassistantweb.WithPlainHTTP())
	}
	if len(f.Plain.For) > 0 {
		opts = append(opts, homeassistantweb.WithPlainHTTPFor(f.Plain.For...))
	}

	web, err := homeassistantwebclient.New(f.Server, f.Token, opts...)

	return web, f.plainSaid(err)
}

// plainSaid is a refusal of a plain http address that says how to allow this one, or any; any other error is as it was.
func (f *FlagData) plainSaid(err error) error {
	if errors.Is(err, homeassistantws.ErrPlainHTTP) {
		return fmt.Errorf("%w; %s", err, f.Plain.Hint(settings.From{Prefix: envPrefix}, f.Server))
	}

	return err
}

// DefaultToolsets is what the binary registers when neither --toolsets nor --allow-tools is given: enough to know which Home Assistant this
// is and what it holds, and the audits that find what is wrong with it, which is what the server is for; nothing that writes. Every tool's
// definition is spent from a client's context before a question is asked, so the rest is asked for with --toolsets, or --toolsets all.
var DefaultToolsets = []string{"core", "audit"}

// ToolOptions maps the flags onto the tool registration options. An allow list with no --toolsets is the whole choice: it already says which
// tools to load, so the default set is not added to it.
func (f *FlagData) ToolOptions() (tools.Options, error) {
	if err := f.Tools.Check(envPrefix); err != nil {
		return tools.Options{}, err
	}
	sel := f.Tools.WithDefaultSets(DefaultToolsets...)

	return tools.Options{
		EnableWrite:  sel.EnableWrite,
		EnableDelete: sel.EnableDelete,
		Ask:          sel.Ask,
		Toolsets:     sel.Toolsets,
		Allow:        sel.Allow,
		Deny:         sel.Deny,
		Undo:         f.Undo,
		UndoDir:      f.UndoDir,
		TimeZone:     f.TimeZone,
	}, nil
}
