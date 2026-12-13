package cmd

import (
	"strings"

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

		if sum := c.Summary(); sum != nil {
			sum.SetShouldEmail(changesOrErrorsOnly)
		}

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
			sum.SetCounter("created", int64(runner.Created))
			sum.SetCounter("updated", int64(runner.Updated))
			sum.SetCounter("deleted", int64(runner.Deleted))
			sum.SetCounter("skipped", int64(runner.Skipped))
			sum.SetCounter("failed", int64(runner.Failed))
			sum.AddLinef("created=%d updated=%d deleted=%d skipped=%d failed=%d",
				runner.Created, runner.Updated, runner.Deleted, runner.Skipped, runner.Failed)
		}
		logger.Info("sync complete")
		return nil
	}
}

func changesOrErrorsOnly(snap apprun.SummarySnapshot) bool {
	if strings.Contains(snap.Status, "failed") || snap.Error != "" || len(snap.Errors) > 0 {
		return true
	}
	return snap.Counters["created"] > 0 || snap.Counters["updated"] > 0 || snap.Counters["deleted"] > 0 || snap.Counters["failed"] > 0
}
