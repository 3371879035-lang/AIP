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
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "aip chat accepts flags only; enter your request after it starts")
		return 2
	}
	session, err := runtimeOptions.open(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}
	return chatSession(ctx, session, input, stdout, stderr)
}

type chatResult struct {
	receipt host.Receipt
	err     error
}

func chatSession(ctx context.Context, session *product.Session, input io.Reader, stdout, stderr io.Writer) int {
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events, unsubscribe, err := session.Subscribe(workCtx, 0)
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}
	defer unsubscribe()
	fmt.Fprintf(stdout, "AIP conversation %s\n", session.ConversationID())
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	lines := make(chan string)
	readError := make(chan error, 1)
	go func() {
		defer func() { readError <- scanner.Err(); close(lines) }()
		for scanner.Scan() {
			select {
			case lines <- strings.TrimSpace(scanner.Text()):
			case <-workCtx.Done():
				return
			}
		}
	}()
	results := make(chan chatResult, 1)
	var pending []string
	var busy bool
	var cancelTurn context.CancelFunc
	var runningRun, approvalID, requestID string
	var last host.Receipt
	for lines != nil || busy || len(pending) != 0 {
		if !busy && len(pending) != 0 {
			line := pending[0]
			pending = pending[1:]
			if line == "/history" {
				history, err := session.History()
				if err != nil {
					fmt.Fprintf(stderr, "AIP: %v\n", err)
				}
				for _, item := range history {
					fmt.Fprintf(stdout, "you: %s\nAIP: %s\n", item.UserInput, item.Message)
				}
				continue
			}
			busy = true
			prior := last
			requestID, err = productID("request")
			if err != nil {
				fmt.Fprintf(stderr, "AIP: %v\n", err)
				busy = false
				continue
			}
			id := requestID
			turnCtx, stopTurn := context.WithCancel(workCtx)
			cancelTurn = stopTurn
			go func() {
				defer stopTurn()
				receipt, err := chatAction(turnCtx, session, prior, id, line)
				results <- chatResult{receipt, err}
			}()
		}
		select {
		case <-ctx.Done():
			cancel()
			if busy {
				<-results
			}
			return 1
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if !busy {
				continue
			}
			switch event.Kind {
			case host.EventExecutionStarted:
				if event.RequestID == requestID {
					runningRun = event.RunID
					fmt.Fprintln(stdout, "AIP: 正在执行。")
				}
			case host.EventExecutionCallbackFinished:
				if event.RequestID == requestID {
					runningRun = ""
				}
			case host.EventApprovalRequested:
				if event.Approval != nil && event.Approval.ActionPreview != "" {
					approvalID = event.ApprovalID
					fmt.Fprintf(stdout, "需要授权 %s: %s\n/approve %s | /deny %s\n", approvalID, event.Approval.ActionPreview, approvalID, approvalID)
				}
			case host.EventApprovalResolved, host.EventApprovalCancelled:
				if event.ApprovalID == approvalID {
					approvalID = ""
				}
			}
		case line, ok := <-lines:
			if !ok {
				lines = nil
				if err := <-readError; err != nil {
					fmt.Fprintf(stderr, "AIP: read chat input: %v\n", err)
					cancel()
					if busy {
						<-results
					}
					return 1
				}
				break
			}
			if line == "" {
				continue
			}
			command := strings.Fields(line)[0]
			switch command {
			case "/exit", "/quit":
				lines = nil
			case "/stop", "/cancel":
				runID := commandArgument(line, command)
				if runID == "" {
					if busy && runningRun == "" {
						cancelTurn()
						continue
					}
					runID = runningRun
					if !busy {
						runID = last.RunID
					}
				}
				if command == "/cancel" {
					receipt, err := session.Cancel(workCtx, runID, "Cancelled by the user.")
					if err != nil {
						fmt.Fprintf(stderr, "AIP: %v\n", err)
					} else {
						if busy {
							<-results
						}
						busy, runningRun, approvalID = false, "", ""
						last = receipt
						printReceipt(stdout, last)
					}
				} else if err := session.Stop(workCtx, runID); err != nil {
					fmt.Fprintf(stderr, "AIP: %v\n", err)
				}
			case "/approve", "/deny":
				if err := session.AnswerApproval(commandArgument(line, command), command == "/approve"); err != nil {
					fmt.Fprintf(stderr, "AIP: %v\n", err)
				}
			default:
				if busy && runningRun != "" && !strings.HasPrefix(line, "/") {
					id, err := productID("input")
					if err == nil {
						err = session.QueueInput(workCtx, runningRun, id, line)
					}
					if err != nil {
						fmt.Fprintf(stderr, "AIP: %v\n", err)
					} else {
						fmt.Fprintln(stdout, "AIP: 已保存补充要求。")
					}
				} else {
					pending = append(pending, line)
				}
			}
		case result := <-results:
			busy, runningRun, approvalID = false, "", ""
			if result.err != nil {
				fmt.Fprintf(stderr, "AIP: %v\n", result.err)
			} else {
				last = result.receipt
				printReceipt(stdout, last)
			}
		}
		if lines == nil && approvalID != "" {
			fmt.Fprintln(stderr, "AIP: 输入已关闭，尚未批准的操作已停止。")
			cancel()
			if busy {
				result := <-results
				printReceipt(stdout, result.receipt)
			}
			return 1
		}
	}
	return 0
}

func chatAction(ctx context.Context, session *product.Session, last host.Receipt, requestID, line string) (host.Receipt, error) {
	switch strings.Fields(line)[0] {
	case "/verify":
		runID := commandArgument(line, "/verify")
		if runID == "" {
			runID = last.RunID
		}
		return session.Verify(ctx, requestID, runID)
	case "/continue":
		runID := commandArgument(line, "/continue")
		if runID == "" {
			runID = last.RunID
		}
		return session.Continue(ctx, requestID, runID)
	case "/confirm":
		understandingID := commandArgument(line, "/confirm")
		if understandingID == "" {
			understandingID = last.UnderstandingID
		}
		return session.Submit(ctx, product.Turn{
			RequestID:     requestID,
			Text:          "Proceed with the confirmed understanding.",
			ReplyToTurnID: last.TurnID, ConfirmUnderstandingID: understandingID,
		})
	case "/apply":
		fields := strings.Fields(commandArgument(line, "/apply"))
		runID, deliveryID := last.RunID, last.DeliveryID
		if len(fields) > 0 {
			runID = fields[0]
		}
		if len(fields) > 1 {
			deliveryID = fields[1]
		}
		return session.ApplyDelivery(ctx, runID, deliveryID)
	default:
		return session.Submit(ctx, product.Turn{RequestID: requestID, Text: line})
	}
}

func newFlagSet(name string, output io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(output)
	return flags
}

func commandArgument(line, command string) string {
	return strings.TrimSpace(strings.TrimPrefix(line, command))
}
