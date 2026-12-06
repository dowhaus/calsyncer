package cmd

import (
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/calsyncer/internal/caldav"
	"github.com/dowhaus/calsyncer/internal/config"
)

func inspectCmd(c *apprun.Cmd) func() error {
	return func() error {
		cfg, err := config.LoadFromAppConfOrFile(c.Config(), "config.json")
		if err != nil {
			return err
		}

		logger := c.Logger()
		caldavClient, err := caldav.NewCalDAVClient(cfg.Destination, caldav.WithLogger(logger))
		if err != nil {
			return err
		}

		return caldavClient.Inspect(logger)
	}
}
