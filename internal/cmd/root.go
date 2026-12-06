package cmd

import "github.com/dowhaus/apprun"

// RootCmd registers persistent flags, summary hooks, and subcommands.
func RootCmd(c *apprun.Cmd) func() error {
	c.RegisterPersistentString("calendar", "", "", "only operate on a specific source calendar from config")

	c.AddSubCommand("sync", "sync configured iCal feeds to the destination CalDAV calendar", syncCmd)
	c.AddSubCommand("inspect", "inspect destination calendar and show what calsyncer can see", inspectCmd)
	c.AddSubCommand("delete", "delete all events previously synced by calsyncer", deleteCmd)

	c.AddSummary("calsyncer")

	return syncCmd(c)
}
