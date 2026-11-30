package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// progressInterval is how often a waiting tool tells the client that it is
// still working. It is a variable so the tests do not have to wait ten
// seconds to see a notification.
var progressInterval = 10 * time.Second

// waitForJob blocks until the job finishes, telling the client how it goes.
//
// **Progress.** The SDK hands the client the token in the request's `_meta`
// (`progressToken`) and the notification goes out through the session:
// `req.Session.NotifyProgress`. The notification is only sent when the
// client asked for it, because a client that did not send a token has
// nothing to match the notification to.
//
// The advance that is reported is the elapsed time: the CLI writes its
// progress to stdout, and the runner buffers that output until the process
// exits, so the number of files indexed is not observable while the job
// runs. The limit is written down in `bugs.md`.
//
// **Cancelación.** The SDK cancels the context of the request when the
// client sends `notifications/cancelled` for it. That context is the one
// this function watches, so a cancel of the request cancels the job: the
// job is identified, so it becomes a `job_cancel`.
func (d Deps) waitForJob(ctx context.Context, req *mcp.CallToolRequest, id string) (*mcp.CallToolResult, any, error) {
	token := req.Params.GetProgressToken()
	ticker := time.NewTicker(progressInterval)
	defer ticker.Stop()
	started := time.Now()
	for {
		job, ok := d.Jobs.Get(id)
		if !ok {
			return d.fail(fmt.Errorf("job %s no existe", id)), nil, nil
		}
		if job.Done {
			out, _ := json.MarshalIndent(job, "", "  ")
			return text(string(out)), jobOutput(job), nil
		}
		select {
		case <-ctx.Done():
			// El cliente canceló la llamada: el job está identificado, así
			// que se cancela también.
			d.Jobs.Cancel(id)
			return d.fail(fmt.Errorf("job %s cancelado", id)), nil, nil
		case <-ticker.C:
			if token == nil {
				continue
			}
			_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: token,
				Progress:      time.Since(started).Seconds(),
				Total:         0,
				Message:       fmt.Sprintf("job %s en curso", id),
			})
		}
	}
}
