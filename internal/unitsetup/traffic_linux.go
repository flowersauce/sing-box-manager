package unitsetup

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type Connection struct {
	ID          string `json:"id"`
	Network     string `json:"network"`
	Destination string `json:"destination"`
	Inbound     string `json:"inbound"`
	Outbound    string `json:"outbound"`
	Rate        string `json:"rate,omitempty"`
	Total       string `json:"total"`
}

func (c *GroupsClient) Connections(ctx context.Context, rates bool) ([]Connection, error) {
	columns := "id,network,destination,inbound,outbound,total"
	if rates {
		columns += ",rate"
	}
	query := ctx
	if rates {
		var cancel context.CancelFunc
		query, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	out, err := apiQuery(query, c.binary, c.endpoint, c.key, "connection", "list", "--columns", columns)
	// An idle native subscription may never emit its second event.
	if rates && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return c.Connections(ctx, false)
	}
	if err != nil {
		return nil, err
	}
	rows := []Connection{}
	if out == "" {
		return rows, nil
	}
	for _, line := range strings.Split(out, "\n") {
		v := strings.Split(line, "\t")
		if len(v) != strings.Count(columns, ",")+1 {
			return nil, errors.New(i18n.T("monitor.parse"))
		}
		row := Connection{ID: v[0], Network: v[1], Destination: v[2], Inbound: v[3], Outbound: v[4], Total: v[5]}
		if rates {
			row.Rate = v[6]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

type Traffic struct {
	Uplink   string `json:"uplink"`
	Downlink string `json:"downlink"`
}

func (c *GroupsClient) Traffic(ctx context.Context) (Traffic, error) {
	out, err := apiQuery(ctx, c.binary, c.endpoint, c.key, "status")
	var t Traffic
	if err != nil {
		return t, err
	}
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, ":")
		switch k {
		case "Uplink":
			t.Uplink = strings.TrimSpace(v)
		case "Downlink":
			t.Downlink = strings.TrimSpace(v)
		}
	}
	if t.Uplink == "" || t.Downlink == "" {
		return t, errors.New(i18n.T("monitor.parse"))
	}
	return t, nil
}
