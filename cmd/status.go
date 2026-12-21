package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/yuyudeqiu/chronicle/internal/service"
)

var historyCmd = &cobra.Command{
	Use:   "history <id>",
	Short: "List task status changes, oldest first",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		changes, err := service.StatusHistory(args[0])
		if err != nil {
			return err
		}
		if jsonOutput {
			return printJSON(cmd, changes)
		}
		if len(changes) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "No status changes recorded.")
		}
		for _, c := range changes {
			label := ""
			if c.UndoOf != nil {
				label = fmt.Sprintf(" [undo #%d]", *c.UndoOf)
			} else if c.UndoneAt != nil {
				label = " [undone]"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "#%d  %s  %s → %s%s\n", c.ID, c.CreatedAt.Local().Format("2006-01-02 15:04:05"), c.FromStatus, c.ToStatus, label)
		}
		return nil
	},
}

var undoCmd = &cobra.Command{
	Use:   "undo <id>",
	Short: "Restore the status before the latest change",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		expected, err := cmd.Flags().GetInt64("change-id")
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("change-id") && expected <= 0 {
			return fmt.Errorf("--change-id must be positive")
		}
		task, err := service.UndoStatus(args[0], expected)
		if err != nil {
			return err
		}
		if jsonOutput {
			return printJSON(cmd, task)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Status restored: %s → %s\n", task.StatusChange.FromStatus, task.Status)
		return nil
	},
}

func init() {
	undoCmd.Flags().Int64("change-id", 0, "Require this change to still be the latest")
	rootCmd.AddCommand(historyCmd, undoCmd)
}
