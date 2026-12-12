package testenv

import (
	"context"
	"fmt"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant/homeassistantclient"
)

// LocalBackups is where a Home Assistant keeps backups on its own disk: backup.local on its own, hassio.local under the Supervisor.
func LocalBackups(ctx context.Context, ha *homeassistantclient.Client) (string, error) {
	agents, err := ha.BackupAgents.Info(ctx)
	if err != nil {
		return "", err
	}

	var named []string
	for _, a := range agents.Answer.Agents {
		if strings.HasSuffix(a.AgentId, ".local") {
			return a.AgentId, nil
		}
		named = append(named, a.AgentId)
	}

	return "", fmt.Errorf("none of the places this Home Assistant keeps backups is on its own disk: %v", named)
}
