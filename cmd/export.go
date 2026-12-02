package cmd

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/yuyudeqiu/chronicle/internal/config"
	"github.com/yuyudeqiu/chronicle/internal/service"
)

var exportCmd = &cobra.Command{
	Use:   "export [output-path]",
	Short: "Export the entire database to a file",
	Long: `Export a consistent SQLite snapshot to the specified path.
If no path is given, exports to chronicle-export-{timestamp}.db in the current directory.`,
	Args:              cobra.MaximumNArgs(1),
	PersistentPreRunE: prepareDataDir,
	RunE: func(cmd *cobra.Command, args []string) error {
		dbPath := config.GetDBPath()
		outputPath := "chronicle-export-" + time.Now().Format("20060102_150405") + ".db"
		if len(args) > 0 {
			outputPath = args[0]
		}
		if err := service.ExportDatabase(dbPath, outputPath); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "✅ Database exported successfully\n   Source: %s\n   Dest:   %s\n", dbPath, outputPath)
		return nil
	},
}

var importCmd = &cobra.Command{
	Use:   "import <source-path>",
	Short: "Import a database file, replacing the current data",
	Long: `Import a previously exported SQLite database file, replacing all current data.
Stop other Chronicle clients using this database before importing.
Use --force to skip confirmation.`,
	Args:              cobra.ExactArgs(1),
	PersistentPreRunE: prepareDataDir,
	RunE: func(cmd *cobra.Command, args []string) error {
		sourcePath := args[0]
		dbPath := config.GetDBPath()
		if _, err := os.Stat(sourcePath); err != nil {
			return fmt.Errorf("stat import source: %w", err)
		}

		out := cmd.OutOrStdout()
		force, _ := cmd.Flags().GetBool("force")
		if !force {
			fmt.Fprintf(out, "⚠️  This will replace the current database at %s. Continue? (yes/no): ", dbPath)
			var response string
			if _, err := fmt.Fscanln(cmd.InOrStdin(), &response); err != nil {
				return fmt.Errorf("read import confirmation: %w", err)
			}
			if response != "yes" {
				fmt.Fprintln(out, "Import cancelled.")
				return nil
			}
		}

		backupPath, err := service.ImportDatabase(sourcePath, dbPath)
		if backupPath != "" {
			fmt.Fprintf(out, "   Auto-backup saved to: %s\n", backupPath)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "✅ Database imported successfully\n   Source: %s\n   Dest:   %s\n", sourcePath, dbPath)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(exportCmd, importCmd)
	importCmd.Flags().Bool("force", false, "Skip confirmation prompt")
}
