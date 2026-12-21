package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/yuyudeqiu/chronicle/internal/service"
)

var historyCmd = &cobra.Command{
	Use:   "history [id]",
	Short: "Show task history or use --recent N across tasks",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		flags := cmd.Flags()
		recent, _ := flags.GetInt("recent")
		limit, _ := flags.GetInt("limit")
		to, _ := flags.GetString("to")
		var id string
		if len(args) == 0 {
			if recent <= 0 || flags.Changed("limit") {
				return fmt.Errorf("use history --recent N with a positive count and no --limit")
			}
			limit = recent
		} else {
			id = args[0]
			if id == "" || flags.Changed("recent") || (flags.Changed("limit") && limit <= 0) {
				return fmt.Errorf("use history <id> with an optional positive --limit")
			}
		}
		if flags.Changed("to") && to == "" {
			return fmt.Errorf("--to requires a status")
		}
		changes, err := service.QueryHistory(id, limit, to)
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
			if id == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s (%s)  ", c.TaskTitle, c.TaskID)
			}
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
		if dry, _ := cmd.Flags().GetBool("dry-run"); dry {
			preview, err := service.PreviewUndo(args[0], expected)
			if err != nil {
				return err
			}
			if jsonOutput {
				return printJSON(cmd, preview)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Preview: %s (%s)\nCurrent: %s\nRestore: %s\nChanged: %s (change #%d)\n", preview.Title, preview.TaskID, preview.CurrentStatus, preview.RestoreStatus, preview.ChangedAt.Local().Format("2006-01-02 15:04:05"), preview.ChangeID)
			return nil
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
	undoCmd.Flags().Bool("dry-run", false, "Preview the undo without changing task data")
	historyCmd.Flags().Int("recent", 0, "Show N latest changes across tasks, newest first")
	historyCmd.Flags().Int("limit", 0, "Show the last N matching changes for one task, oldest first")
	historyCmd.Flags().String("to", "", "Filter by destination status before limiting")
	rootCmd.AddCommand(historyCmd, undoCmd)
}
