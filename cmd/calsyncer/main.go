package main

import (
	"github.com/dowhaus/apprun"
	"github.com/dowhaus/calsyncer/internal/cmd"
)

func main() {
	myApp := apprun.NewCLI(
		cmd.RootCmd,
		"calsyncer",
		"Sync iCal feeds into a shared CalDAV calendar",
		apprun.WithAutoDotEnv(true),
	)
	myApp.Run()
}
