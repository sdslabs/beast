package main

import (
	"os"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
)

// automatically generate documentation for beast cli using cobra markdown docs
var cmdRef = &cobra.Command{
	Use:   "cmdref [-r]",
	Short: "Generate beast command reference",
	Run: func(cmd *cobra.Command, args []string) {
		directory := RefDirectory
		if directory == "" {
			directory = DEFAULT_CMDREF_DIRECTORY
		}

		if err := os.MkdirAll(directory, 0755); err != nil {
			log.Fatalf("create command reference directory: %v", err)
		}
		if err := doc.GenMarkdownTree(rootCmd, directory); err != nil {
			log.Fatal(err)
		}
	},
}
