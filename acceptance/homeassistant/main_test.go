//go:build acceptance

// Package homeassistant_test runs the client against a real Home Assistant, the throwaway one .scripts/testenv.sh starts.
package homeassistant_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/katbyte/go-kt/mcp/acctest"
	"github.com/katbyte/home-assistant-mcp/lib/testenv"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
	"github.com/katbyte/home-assistant-mcp/sdk/homeassistantws"
)

// env is the throwaway Home Assistant every test here runs against.
var env *testenv.Env

func TestMain(m *testing.M) {
	var err error
	if env, err = testenv.FromEnv(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := pretend(); err != nil {
		fmt.Fprintln(os.Stderr, "acceptance setup:", err)
		os.Exit(1)
	}

	code := m.Run()
	if err := env.Save(); err != nil {
		fmt.Fprintln(os.Stderr, "noting what the commands answered:", err)
		code = 1
	}

	// every operation of the web client must have been called by something above, or be excused. Only a whole run can say that.
	if code == 0 && acctest.WholeRun() {
		problems, total, err := webUncovered()
		if err != nil {
			fmt.Fprintln(os.Stderr, "checking which operations of the web client were called:", err)
			code = 1
		}
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, "web client:", problem)
			code = 1
		}
		fmt.Fprintf(os.Stderr, "web client: %d operations, %d of them left uncalled or wrongly excused\n", total, len(problems))
	}

	os.Exit(code)
}

// pretend sets MQTT up on the Home Assistant and announces the pretend devices the suites keep standing, before any test looks for them.
func pretend() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := env.Broker(ctx); err != nil {
		return err
	}
	if err := env.ESPHome(ctx); err != nil && !errors.Is(err, testenv.ErrNoESPHome) {
		return err
	}
	if err := env.Zigbee(ctx); err != nil && !errors.Is(err, testenv.ErrNoZigbee) {
		return err
	}

	conn, err := env.Connect()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	ha, err := homeassistantclient.New(conn)
	if err != nil {
		return err
	}

	return testenv.Pretending(ha).Standing(ctx)
}

// live is a connection to the Home Assistant and the generated client calling through it, closed when the test ends.
func live(t *testing.T) (*homeassistantws.Conn, *homeassistantclient.Client) {
	t.Helper()

	conn, err := env.Connect()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ha, err := homeassistantclient.New(conn)
	if err != nil {
		t.Fatal(err)
	}

	return conn, ha
}
