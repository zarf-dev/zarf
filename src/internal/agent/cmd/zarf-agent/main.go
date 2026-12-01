// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package main is the entry point for the Zarf Agent binary.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/zarf-dev/zarf/src/internal/agent"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

func main() {
	if err := run(); err != nil {
		logger.Default().Error(err.Error())
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	l, err := logger.New(logger.Config{Level: logger.Debug, Format: logger.FormatConsole})
	if err != nil {
		return err
	}
	logger.SetDefault(l)
	return agent.StartWebhook(logger.WithContext(ctx, l))
}
