package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/product"
)

func runProductChat(ctx context.Context, arguments []string, input io.Reader, stdout, stderr io.Writer) int {
	flags := newFlagSet("aip chat", stderr)
	runtimeOptions := registerProductRuntimeFlags(flags)
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	session, err := runtimeOptions.open(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "AIP conversation %s\n", session.ConversationID())
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var last host.Receipt
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if line == "/exit" || line == "/quit" {
			return 0
		}
		var receipt host.Receipt
		var actionErr error
		switch {
		case strings.HasPrefix(line, "/continue"):
			runID := commandArgument(line, "/continue")
			if runID == "" {
				runID = last.RunID
			}
			receipt, actionErr = session.Continue(ctx, "", runID)
		case strings.HasPrefix(line, "/confirm"):
			understandingID := commandArgument(line, "/confirm")
			if understandingID == "" {
				understandingID = last.UnderstandingID
			}
			receipt, actionErr = session.Submit(ctx, product.Turn{
				Text:          "Proceed with the confirmed understanding.",
				ReplyToTurnID: last.TurnID, ConfirmUnderstandingID: understandingID,
			})
		case strings.HasPrefix(line, "/stop"):
			runID := commandArgument(line, "/stop")
			if runID == "" {
				runID = last.RunID
			}
			actionErr = session.Stop(ctx, runID)
			if actionErr == nil {
				receipt, actionErr = session.Inspect(runID)
			}
		case strings.HasPrefix(line, "/cancel"):
			runID := commandArgument(line, "/cancel")
			if runID == "" {
				runID = last.RunID
			}
			receipt, actionErr = session.Cancel(ctx, runID, "Cancelled by the user.")
		case strings.HasPrefix(line, "/approve"):
			actionErr = session.AnswerApproval(commandArgument(line, "/approve"), true)
		case strings.HasPrefix(line, "/deny"):
			actionErr = session.AnswerApproval(commandArgument(line, "/deny"), false)
		case strings.HasPrefix(line, "/apply"):
			fields := strings.Fields(commandArgument(line, "/apply"))
			runID, deliveryID := last.RunID, last.DeliveryID
			if len(fields) > 0 {
				runID = fields[0]
			}
			if len(fields) > 1 {
				deliveryID = fields[1]
			}
			receipt, actionErr = session.ApplyDelivery(ctx, runID, deliveryID)
		case line == "/history":
			history, historyErr := session.History()
			actionErr = historyErr
			for _, item := range history {
				fmt.Fprintf(stdout, "you: %s\nAIP: %s\n", item.UserInput, item.Message)
			}
			continue
		default:
			receipt, actionErr = session.Submit(ctx, product.Turn{Text: line})
		}
		if actionErr != nil {
			fmt.Fprintf(stderr, "AIP: %v\n", actionErr)
			continue
		}
		if receipt.ConversationID != "" || receipt.Message != "" || receipt.RunID != "" {
			last = receipt
			printReceipt(stdout, receipt)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(stderr, "AIP: read chat input: %v\n", err)
		return 1
	}
	return 0
}

func newFlagSet(name string, output io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(output)
	return flags
}

func commandArgument(line, command string) string {
	return strings.TrimSpace(strings.TrimPrefix(line, command))
}
