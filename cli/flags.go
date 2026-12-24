package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/katbyte/go-kt/clog"
	"github.com/katbyte/go-kt/mcp/server"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantweb/homeassistantwebclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
	"github.com/katbyte/home-assistant-mcp/tools"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type FlagData struct {
	Server string `mapstructure:"server"`
	Token  string `mapstructure:"token"`

	ReadOnly     bool     `mapstructure:"read-only"`
	EnableWrite  bool     `mapstructure:"enable-write"`
	EnableDelete bool     `mapstructure:"enable-delete"`
	Ask          bool     `mapstructure:"ask"`
	Toolsets     []string `mapstructure:"toolsets"`
	AllowTools   []string `mapstructure:"allow-tools"`
	DenyTools    []string `mapstructure:"deny-tools"`
	Listen       string   `mapstructure:"listen"`
	AuthToken    string   `mapstructure:"auth-token"`
	AllowNoAuth  bool     `mapstructure:"allow-no-auth"`
	Undo         bool     `mapstructure:"undo"`
	UndoDir      string   `mapstructure:"undo-dir"`
	TimeZone     string   `mapstructure:"time-zone"`
}

// configName is the settings file read from $HOME and from the working directory.
const configName = ".home-assistant-mcp"

// envNames binds each flag to its environment variable.
var envNames = map[string]string{
	"server":        "HOME_ASSISTANT_SERVER",
	"token":         "HOME_ASSISTANT_TOKEN",
	"read-only":     "HOME_ASSISTANT_READ_ONLY",
	"enable-write":  "HOME_ASSISTANT_ENABLE_WRITE",
	"enable-delete": "HOME_ASSISTANT_ENABLE_DELETE",
	"ask":           "HOME_ASSISTANT_ASK",
	"toolsets":      "HOME_ASSISTANT_TOOLSETS",
	"allow-tools":   "HOME_ASSISTANT_ALLOW_TOOLS",
	"deny-tools":    "HOME_ASSISTANT_DENY_TOOLS",
	"listen":        "HOME_ASSISTANT_LISTEN",
	"auth-token":    "HOME_ASSISTANT_AUTH_TOKEN",
	"allow-no-auth": "HOME_ASSISTANT_ALLOW_NO_AUTH",
	"undo":          "HOME_ASSISTANT_UNDO",
	"undo-dir":      "HOME_ASSISTANT_UNDO_DIR",
	"time-zone":     "HOME_ASSISTANT_TIME_ZONE",
}

func configureFlags(root *cobra.Command) error {
	pflags := root.PersistentFlags()

	pflags.StringP("server", "s", "", "the Home Assistant's address as a browser takes it, e.g. http://homeassistant.local:8123")
	pflags.StringP("token", "t", "", "a long-lived access token, made on the Security page of a Home Assistant user's profile (consider exporting to HOME_ASSISTANT_TOKEN instead)")

	pflags.Bool("enable-write", false, "register the tools that change something; without it every tool only reads")
	pflags.Bool("enable-delete", false, "register the tools that delete as well; needs --enable-write")
	pflags.Bool("ask", false, "ask the person at the client before each call of a tool that changes or deletes, refusing a client that cannot ask; needs --enable-write")
	pflags.Bool("undo", false, "have each change keep what it changed in a file first and answer the file, which the undo tool takes to put it back; needs --enable-write")
	pflags.String("undo-dir", "", "where the undo files are kept (default ~/.local/state/home-assistant-mcp/undos)")
	pflags.Bool("read-only", false, "register only tools that never change anything: the default, said out loud, and refused beside --enable-write or --ask")
	pflags.StringSlice("toolsets", nil, "groups of tools to register: all, "+strings.Join(tools.ToolsetOrder, ", ")+" (core and audit by default; core is always included; all leaves out service_call and backup_restore, which actions and backups add), or a resource family like device")
	pflags.StringSlice("allow-tools", nil, "tools to register by name, prefix globs like device_*, or the essential preset: added to the --toolsets given, or with no --toolsets the only tools registered")
	pflags.StringSlice("deny-tools", nil, "never register these tools: names or prefix globs like *_delete; it is how a toolset is narrowed")
	pflags.String("listen", "", "serve MCP over HTTP on this address (e.g. :8080) instead of stdio")
	pflags.String("auth-token", "", "bearer token required on the HTTP endpoint (consider exporting to HOME_ASSISTANT_AUTH_TOKEN instead)")
	pflags.Bool("allow-no-auth", false, "serve HTTP with no bearer token: anyone who can reach the port can use every tool")
	pflags.String("time-zone", "", "the time zone answers give their times in, as America/Vancouver or UTC (default the home's own)")

	for name, env := range envNames {
		if err := viper.BindPFlag(name, pflags.Lookup(name)); err != nil {
			return fmt.Errorf("error binding '%s' flag: %w", name, err)
		}

		if err := viper.BindEnv(name, env); err != nil {
			return fmt.Errorf("error binding '%s' to env '%s' : %w", name, env, err)
		}
	}

	readConfigFiles()

	// a config file spells a setting the way the environment does, with or without the prefix - ENABLE_WRITE or HOME_ASSISTANT_ENABLE_WRITE for
	// --enable-write - and viper only matches a key spelled as the flag is, so every two-word setting would be ignored. Carried across as
	// defaults, they still lose to a flag or the environment.
	for name, env := range envNames {
		for _, alt := range []string{strings.ReplaceAll(name, "-", "_"), strings.ToLower(env)} {
			if alt != name && viper.InConfig(alt) {
				viper.SetDefault(name, viper.Get(alt))

				break
			}
		}
	}

	return nil
}

// readConfigFiles reads ~/.home-assistant-mcp and then ./.home-assistant-mcp over it, setting by setting: the home file holds the usual settings
// and a project's file changes the ones it names. viper on its own reads only the first file it finds, so a project file that set one thing
// would lose the address and token from home.
func readConfigFiles() {
	viper.SetConfigType("env")

	var files []string
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, configName))
	}
	if wd, err := os.Getwd(); err == nil && (len(files) == 0 || filepath.Join(wd, configName) != files[0]) {
		files = append(files, filepath.Join(wd, configName))
	}

	read := false
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		viper.SetConfigFile(f)
		merge := viper.ReadInConfig
		if read {
			merge = viper.MergeInConfig
		}
		if err := merge(); err != nil {
			clog.Log.Errorf("Error reading config file %s: %v", f, err)

			continue
		}
		read = true
	}
}

// GetFlags returns the fully populated FlagData. It is read from viper, not from the flags themselves, because the flags hold only what was
// typed on the command line and viper lays the environment and the config file over that.
func GetFlags() *FlagData {
	var f FlagData
	if err := viper.Unmarshal(&f); err != nil {
		clog.Log.Fatalf("failed to unmarshal configuration: %v", err)
	}

	return &f
}

// NewConn is a connection to the configured Home Assistant. Nothing is dialled until it is first called on. Without --enable-write the
// connection itself refuses every command that changes something, whatever tool asked for it.
func (f *FlagData) NewConn() (*homeassistantws.Conn, error) {
	if !f.EnableWrite {
		return homeassistantws.New(f.Server, f.Token, homeassistantws.ReadsOnly(homeassistant.IsRead))
	}

	return homeassistantws.New(f.Server, f.Token)
}

// NewWeb is a client of the configured Home Assistant's web API, which the tools use for what the socket cannot do, such as saving an
// automation. Like the connection, without --enable-write it refuses every request that changes something.
func (f *FlagData) NewWeb() (*homeassistantwebclient.Client, error) {
	if !f.EnableWrite {
		return homeassistantwebclient.New(f.Server, f.Token, homeassistantweb.ReadsOnly(nil))
	}

	return homeassistantwebclient.New(f.Server, f.Token)
}

// DefaultToolsets is what the binary registers when neither --toolsets nor --allow-tools is given: enough to know which Home Assistant this
// is and what it holds, and the audits that find what is wrong with it, which is what the server is for; nothing that writes. Every tool's
// definition is spent from a client's context before a question is asked, so the rest is asked for with --toolsets, or --toolsets all.
var DefaultToolsets = []string{"core", "audit"}

// ToolOptions maps the flags onto the tool registration options. An allow list with no --toolsets is the whole choice: it already says which
// tools to load, so the default set is not added to it.
//
// A session only reads unless --enable-write says otherwise. --read-only is taken because the other katbyte MCP servers are started with it,
// and here says what is already so: beside --enable-write or --ask it is a contradiction, and refused.
func (f *FlagData) ToolOptions() (tools.Options, error) {
	if f.ReadOnly && f.EnableWrite {
		return tools.Options{}, errors.New("--read-only and --enable-write contradict each other: give one")
	}
	if f.ReadOnly && f.Ask {
		return tools.Options{}, errors.New("--read-only and --ask contradict each other: give one")
	}

	sets := f.Toolsets
	if len(sets) == 0 && len(f.AllowTools) == 0 {
		sets = DefaultToolsets
	}

	return tools.Options{
		EnableWrite:  f.EnableWrite,
		EnableDelete: f.EnableDelete,
		Ask:          f.Ask,
		Toolsets:     sets,
		Allow:        f.AllowTools,
		Deny:         f.DenyTools,
		Undo:         f.Undo,
		UndoDir:      f.UndoDir,
		TimeZone:     f.TimeZone,
	}, nil
}

// serveOptions is how this tool serves: stdio, or HTTP at --listen behind --auth-token, with the health probe a container asks outside the
// check.
func (f *FlagData) serveOptions() server.Options {
	return server.Options{
		Listen:      f.Listen,
		AuthToken:   f.AuthToken,
		AllowNoAuth: f.AllowNoAuth,
		Name:        "home-assistant-mcp",
		EnvPrefix:   "HOME_ASSISTANT",
	}
}
