package cli

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/replay"
)

func newReplayCmd() *cobra.Command {
	var o replay.Options

	cmd := &cobra.Command{
		Use:   "replay <recording.jsonl>",
		Short: "Replay a --record-requests file against a build server and report latencies",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.File = args[0]
			o.Out = os.Stdout
			return replay.Run(o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.BaseURL, "url", "http://127.0.0.1:8080", "Base URL of the build server")
	f.BoolVar(&o.Timed, "timed", false, "Keep the recorded gaps between requests (default: as fast as possible)")
	f.IntVar(&o.Concurrency, "concurrency", 1, "Parallel requests when not --timed")
	return cmd
}
