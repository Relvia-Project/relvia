// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
)

// cmdLog shows the daemon's recent log, or its level.
func cmdLog(g globals, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "level" {
		var res api.LogTail
		switch len(args) {
		case 1:
			if err := call(g, "log.tail", api.LogTailParams{Max: 1}, &res); err != nil {
				return err
			}
		case 2:
			if err := call(g, "log.setLevel", api.LogLevelParams{Level: args[1]}, &res); err != nil {
				return err
			}
		default:
			return errors.New("usage: relvia log level [debug|info|warn|error]")
		}
		fmt.Fprintln(out, res.Level)
		return nil
	}

	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	n := fs.Int("n", 50, "how many recent lines")
	follow := fs.Bool("f", false, "keep showing new lines")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: relvia log [-n N] [-f]")
	}
	c, ctx, cancel, err := connect(g)
	if err != nil {
		return err
	}
	defer c.Close()
	if *follow {
		cancel() // the request timeout applies per call below
	} else {
		defer cancel()
	}
	params := api.LogTailParams{Max: *n}
	for {
		var res api.LogTail
		if *follow {
			cctx, ccancel := context.WithTimeout(context.Background(), g.timeout)
			err = c.Call(cctx, "log.tail", params, &res)
			ccancel()
		} else {
			err = c.Call(ctx, "log.tail", params, &res)
		}
		if err != nil {
			return err
		}
		for _, l := range res.Lines {
			fmt.Fprintln(out, l.Text)
		}
		if !*follow {
			return nil
		}
		params.After, params.Max = res.Next, 0
		time.Sleep(time.Second)
	}
}
