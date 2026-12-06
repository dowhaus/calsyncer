package cmd

import (
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/calsyncer/internal/caldav"
	"github.com/dowhaus/calsyncer/internal/config"
	"github.com/dowhaus/calsyncer/internal/ical"
	"github.com/dowhaus/calsyncer/internal/syncer"
)

func syncCmd(c *apprun.Cmd) func() error {
	return func() error {
		cfg, err := config.LoadFromAppConfOrFile(c.Config(), "config.json")
		if err != nil {
			return err
		}

		logger := c.Logger()
		update := c.GetBool("update")
		calendar := c.GetString("calendar")

		caldavClient, err := caldav.NewCalDAVClient(cfg.Destination, caldav.WithLogger(logger))
		if err != nil {
			return err
		}

		icalFetcher := ical.NewHTTPFetcher(ical.WithLogger(logger))

		runner, err := syncer.NewSyncer(
			syncer.WithCalDAVClient(caldavClient),
			syncer.WithICalFetcher(icalFetcher),
			syncer.WithConfig(cfg),
			syncer.WithLogger(logger),
			syncer.WithUpdate(update),
			syncer.WithSingleCalendar(calendar),
		)
		if err != nil {
			return err
		}

		if err := runner.Run(); err != nil {
			return err
		}

		if sum := c.Summary(); sum != nil {
			sum.SetField("calendar", calendar)
			sum.SetField("update", update)
		}
		logger.Info("sync complete")
		return nil
	}
}
