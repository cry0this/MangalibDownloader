package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:           "MangalibDownloader",
	Short:         "Download manga from mangalib.me",
	Long:          `Download manga from mangalib.me as an interactive CLI or a web service`,
	SilenceUsage:  true,
	SilenceErrors: true,
	// print help when invoked without a subcommand
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(downloadCmd)
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Printf("ERROR: %v\n", err)
		os.Exit(1)
	}
}
