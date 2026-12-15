// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package actions contains functions for running component actions within Zarf packages.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/zarf-dev/zarf/src/api"
	ptmpl "github.com/zarf-dev/zarf/src/internal/packager/template"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/template"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/pkg/utils/exec"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/pkg/variables"
	"github.com/zarf-dev/zarf/src/pkg/wait"
)

// RunOptions configures optional action execution behavior.
type RunOptions struct {
	DefaultConfig  api.ActionDefaults
	VariableConfig *variables.VariableConfig
	Values         value.Values
	StateAccess    template.StateAccess
}

type waitProgressKey struct{}

// WithWaitProgress enables info-level milestones for waits run with ctx.
func WithWaitProgress(ctx context.Context) context.Context {
	return context.WithValue(ctx, waitProgressKey{}, true)
}

// Run runs all provided actions.
func Run(ctx context.Context, basePath string, actions []api.Action, opts RunOptions) error {
	if opts.VariableConfig == nil {
		opts.VariableConfig = ptmpl.GetZarfVariableConfig(ctx, false)
	}

	for _, a := range actions {
		if err := runAction(ctx, basePath, opts.DefaultConfig, a, opts.VariableConfig, opts.Values, opts.StateAccess); err != nil {
			return err
		}
	}
	return nil
}

// Run commands that a component has provided.
func runAction(ctx context.Context, basePath string, defaultCfg api.ActionDefaults, action api.Action, variableConfig *variables.VariableConfig, values value.Values, stateAccess template.StateAccess) error {
	var cmdEscaped string
	var err error
	cmd := action.Cmd
	l := logger.From(ctx)
	start := time.Now()

	tmplObjs, err := template.NewObjects(values).
		WithConstants(variableConfig.GetConstants()).
		WithVariables(variableConfig.GetSetVariableMap()).
		WithState(stateAccess)
	if err != nil {
		return err
	}

	if action.Wait != nil {
		attrs := []logger.Attr{logger.String("phase", "verification")}
		if action.Description != "" {
			attrs = append(attrs, logger.String("description", action.Description))
		}
		if cluster := action.Wait.Cluster; cluster != nil {
			// Bind the declared target before expanding wait templates, which can reference credentials.
			attrs = append(attrs, logger.String("kind", cluster.Kind), logger.String("identifier", cluster.Name))
			if cluster.Namespace != "" {
				attrs = append(attrs, logger.String("namespace", cluster.Namespace))
			}
		} else if network := action.Wait.Network; network != nil {
			attrs = append(attrs, logger.String("protocol", network.Protocol))
		}
		waitCtx := logger.WithAttrs(ctx, attrs...)
		waitLog := logger.From(waitCtx)
		logMilestone := waitLog.Debug
		if ctx.Value(waitProgressKey{}) == true {
			logMilestone = waitLog.Info
		}
		logMilestone("verification", logger.Event(logger.Started))
		err := runWaitAction(waitCtx, action, variableConfig, tmplObjs)
		if err != nil {
			return logger.WrapErr(waitCtx, err)
		}
		logMilestone("verification", logger.Event(logger.Completed), logger.Duration(time.Since(start)))
		return nil
	}

	if action.Description != "" {
		cmdEscaped = action.Description
	} else {
		cmdEscaped = helpers.Truncate(cmd, 60, false)
	}

	// Apply go-templates in cmds if templating is enabled
	if action.EnableTemplating {
		cmd, err = template.Apply(ctx, cmd, tmplObjs)
		if err != nil {
			return logger.RedactError(err, fmt.Sprintf("could not template cmd %s", cmdEscaped))
		}
	}

	actionDefaults := actionGetCfg(ctx, defaultCfg, action, variableConfig.GetAllTemplates())
	actionDefaults.Dir = filepath.Join(basePath, actionDefaults.Dir)

	if cmd, err = actionCmdMutation(cmd, actionDefaults.Shell, runtime.GOOS); err != nil {
		l.Debug("error mutating command", logger.String("cmd", cmdEscaped), logger.Err(err))
	}

	runCtx := ctx
	shell, shellArgs := exec.GetOSShell(actionDefaults.Shell)
	commandAttrs := []logger.Attr{logger.String("cmd", cmdEscaped), logger.String("shell", shell)}
	if actionDefaults.MaxTotalSeconds > 0 {
		var cancel context.CancelFunc
		timeout := time.Duration(actionDefaults.MaxTotalSeconds) * time.Second
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
		commandAttrs = append(commandAttrs, logger.String("timeout", timeout.String()))
	}
	logger.From(logger.WithAttrs(ctx, commandAttrs...)).Debug("running command")

	execCfg := exec.Config{Env: actionDefaults.Env, Dir: actionDefaults.Dir, Print: !actionDefaults.Silent}
	tryCmd := func() error {
		stdout, _, err := exec.CmdWithContext(runCtx, execCfg, shell, append(shellArgs, cmd)...)
		if err != nil {
			return err
		}

		outTrimmed := strings.TrimSpace(stdout)

		for _, v := range action.SetVariables {
			variableConfig.SetVariable(v.Name, outTrimmed, v.Sensitive, v.AutoIndent, v.Type)
			if err := variableConfig.CheckVariablePattern(v.Name, v.Pattern); err != nil {
				return err
			}
		}
		for _, v := range action.SetValues {
			if err := parseAndSetValue(outTrimmed, v, values); err != nil {
				return err
			}
		}
		return nil
	}

	var lastErr error
	for remaining := actionDefaults.Retries + 1; remaining > 0 && runCtx.Err() == nil; remaining-- {
		lastErr = tryCmd()
		if lastErr == nil {
			l.Debug("completed action", logger.String("cmd", cmdEscaped), logger.Duration(time.Since(start)))
			return nil
		}
		if remaining > 1 && runCtx.Err() == nil {
			l.Debug("retrying action", logger.String("cmd", cmdEscaped), logger.Int("retriesRemaining", remaining-1), logger.Err(lastErr))
		}
	}

	if ctx.Err() != nil {
		return fmt.Errorf("command %q interrupted: %w", cmdEscaped, errors.Join(ctx.Err(), lastErr))
	}
	if runCtx.Err() != nil {
		return fmt.Errorf("command %q timed out after %d seconds: %w", cmdEscaped, actionDefaults.MaxTotalSeconds, errors.Join(runCtx.Err(), lastErr))
	}
	return fmt.Errorf("command %q failed after %d retries: %w", cmdEscaped, actionDefaults.Retries, lastErr)
}

func runWaitAction(ctx context.Context, action api.Action, variableConfig *variables.VariableConfig, tmplObjs template.Objects) error {
	waitCfg := action.Wait

	timeout := 5 * time.Minute
	if action.MaxTotalSeconds != nil && *action.MaxTotalSeconds > 0 {
		timeout = time.Duration(*action.MaxTotalSeconds) * time.Second
	}

	// Apply variable substitution to wait action fields.
	templates := variableConfig.GetAllTemplates()

	// Apply go-templates if templating is enabled, in the same way as regular actions.
	var applyTemplates func(s string) (string, error)
	if action.EnableTemplating {
		applyTemplates = func(s string) (string, error) {
			return template.Apply(ctx, s, tmplObjs)
		}
	}

	switch {
	case waitCfg.Cluster != nil:
		cluster := *waitCfg.Cluster
		cluster.Kind = templateString(cluster.Kind, templates)
		cluster.Name = templateString(cluster.Name, templates)
		cluster.Namespace = templateString(cluster.Namespace, templates)
		cluster.Condition.Expression = templateString(cluster.Condition.Expression, templates)
		if applyTemplates != nil {
			var err error
			if cluster.Kind, err = applyTemplates(cluster.Kind); err != nil {
				return logger.RedactError(err, "could not template wait.cluster.kind")
			}
			if cluster.Name, err = applyTemplates(cluster.Name); err != nil {
				return logger.RedactError(err, "could not template wait.cluster.name")
			}
			if cluster.Namespace, err = applyTemplates(cluster.Namespace); err != nil {
				return logger.RedactError(err, "could not template wait.cluster.namespace")
			}
			if cluster.Condition.Expression, err = applyTemplates(cluster.Condition.Expression); err != nil {
				return logger.RedactError(err, "could not template wait.cluster.condition")
			}
		}
		err := runWaitClusterAction(ctx, &cluster, timeout)
		if err != nil && cluster != *waitCfg.Cluster {
			return logger.RedactError(err, "cluster wait failed")
		}
		return err
	case waitCfg.Network != nil:
		network := *waitCfg.Network
		network.Protocol = templateString(network.Protocol, templates)
		network.Address = templateString(network.Address, templates)
		if applyTemplates != nil {
			var err error
			if network.Protocol, err = applyTemplates(network.Protocol); err != nil {
				return logger.RedactError(err, "could not template wait.network.protocol")
			}
			if network.Address, err = applyTemplates(network.Address); err != nil {
				return logger.RedactError(err, "could not template wait.network.address")
			}
		}
		err := runWaitNetworkAction(ctx, &network, timeout)
		// HTTP waits already redact the address in their returned diagnostics.
		protocol := strings.ToLower(network.Protocol)
		if err != nil && network != *waitCfg.Network && protocol != "http" && protocol != "https" {
			return logger.RedactError(err, "network wait failed")
		}
		return err
	default:
		return fmt.Errorf("wait action is missing a cluster or network")
	}
}

func templateString(s string, templates map[string]*variables.TextTemplate) string {
	// Replace ${VAR} syntax (unambiguous due to braces).
	for key, tmpl := range templates {
		envName := strings.TrimPrefix(strings.TrimSuffix(key, "###"), "###")
		s = strings.ReplaceAll(s, fmt.Sprintf("${%s}", envName), tmpl.Value)
	}

	// Replace bare $VAR syntax, processing longer names first to avoid
	// partial matches (e.g. $ZARF_VAR_NAME matching inside $ZARF_VAR_NAMESPACE).
	keys := make([]string, 0, len(templates))
	for key := range templates {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return len(keys[i]) > len(keys[j])
	})
	for _, key := range keys {
		envName := strings.TrimPrefix(strings.TrimSuffix(key, "###"), "###")
		s = strings.ReplaceAll(s, fmt.Sprintf("$%s", envName), templates[key].Value)
	}
	return s
}

func runWaitClusterAction(ctx context.Context, cluster *api.ActionWaitCluster, timeout time.Duration) error {
	kind := cluster.Kind
	identifier := cluster.Name
	condition := cluster.Condition.Expression
	namespace := cluster.Namespace

	if condition == "" && cluster.Condition.Default == api.WaitForReadiness {
		return wait.ForResourceDefaultReady(ctx, kind, identifier, condition, namespace, timeout)
	}
	return wait.ForResource(ctx, kind, identifier, condition, namespace, timeout)
}

func runWaitNetworkAction(ctx context.Context, network *api.ActionWaitNetwork, timeout time.Duration) error {
	kind := strings.ToLower(network.Protocol)
	identifier := network.Address
	var condition string
	if strings.HasPrefix(kind, "http") && network.Code == 0 {
		condition = "200"
	} else if network.Code != 0 {
		condition = strconv.Itoa(network.Code)
	}

	return wait.ForNetwork(ctx, kind, identifier, condition, timeout)
}

// Perform some basic string mutations to make commands more useful.
func actionCmdMutation(cmd string, shellPref api.Shell, goos string) (string, error) {
	zarfCommand, err := utils.GetFinalExecutableCommand()
	if err != nil {
		return cmd, err
	}

	// Try to patch the zarf binary path in case the name isn't exactly "./zarf".
	cmd = strings.ReplaceAll(cmd, "./zarf ", zarfCommand+" ")

	// Make commands 'more' compatible with Windows OS PowerShell
	if goos == "windows" && (exec.IsPowershell(shellPref.Windows) || shellPref.Windows == "") {
		// Replace "touch" with "New-Item" on Windows as it's a common command, but not POSIX so not aliased by M$.
		// See https://mathieubuisson.github.io/powershell-linux-bash/ &
		// http://web.cs.ucla.edu/~miryung/teaching/EE461L-Spring2012/labs/posix.html for more details.
		cmd = regexp.MustCompile(`^touch `).ReplaceAllString(cmd, `New-Item `)

		// Convert any ${ZARF_VAR_*} or $ZARF_VAR_* to ${env:ZARF_VAR_*} or $env:ZARF_VAR_* respectively
		// (also TF_VAR_* and ZARF_CONST_).
		// https://regex101.com/r/xk1rkw/1
		envVarRegex := regexp.MustCompile(`(?P<envIndicator>\${?(?P<varName>(ZARF|TF)_(VAR|CONST)_([a-zA-Z0-9_-])+)}?)`)
		getFunctions := MatchAllRegex(envVarRegex, cmd)

		for _, get := range getFunctions {
			cmd = strings.ReplaceAll(cmd, get("envIndicator"), fmt.Sprintf("$Env:%s", get("varName")))
		}
	}

	return cmd, nil
}

// Merge the ActionSet defaults with the action config.
func actionGetCfg(_ context.Context, cfg api.ActionDefaults, a api.Action, vars map[string]*variables.TextTemplate) api.ActionDefaults {
	if a.Silent != nil {
		cfg.Silent = *a.Silent
	}

	// Default is no timeout, but add a timeout if one is provided.
	if a.MaxTotalSeconds != nil {
		cfg.MaxTotalSeconds = *a.MaxTotalSeconds
	}

	if a.Retries != nil {
		cfg.Retries = *a.Retries
	}

	if a.Dir != nil {
		cfg.Dir = *a.Dir
	}

	if len(a.Env) > 0 {
		cfg.Env = append(cfg.Env, a.Env...)
	}

	if a.Shell != nil {
		cfg.Shell = *a.Shell
	}

	// Add variables to the environment.
	for k, v := range vars {
		// Remove # from env variable name.
		k = strings.ReplaceAll(k, "#", "")
		// Make terraform variables available to the action as TF_VAR_lowercase_name.
		k1 := strings.ReplaceAll(strings.ToLower(k), "zarf_var", "TF_VAR")
		cfg.Env = append(cfg.Env, fmt.Sprintf("%s=%s", k, v.Value))
		cfg.Env = append(cfg.Env, fmt.Sprintf("%s=%s", k1, v.Value))
	}

	return cfg
}

// MatchAllRegex wraps a get function around each substring match, returning all matches.
func MatchAllRegex(regex *regexp.Regexp, str string) []func(string) string {
	// Validate the string.
	matches := regex.FindAllStringSubmatch(str, -1)

	// Parse the string into its components.
	var funcs []func(string) string
	for _, match := range matches {
		funcs = append(funcs, func(name string) string {
			return match[regex.SubexpIndex(name)]
		})
	}
	return funcs
}

// parseAndSetValue parses the output string according to the setValue type and sets it in the values map.
func parseAndSetValue(output string, setValue api.SetValue, values value.Values) error {
	var val any
	switch setValue.Type {
	case api.SetValueYAML:
		var parsed any
		if err := yaml.Unmarshal([]byte(output), &parsed); err != nil {
			return fmt.Errorf("failed to parse YAML output for setValue %q: %w", setValue.Key, err)
		}
		val = parsed
	case api.SetValueJSON:
		var parsed any
		if err := json.Unmarshal([]byte(output), &parsed); err != nil {
			return fmt.Errorf("failed to parse JSON output for setValue %q: %w", setValue.Key, err)
		}
		val = parsed
	case api.SetValueString, "":
		// Empty Type behaves as api.SetValueString.
		val = output
	default:
		return fmt.Errorf("unknown setValue type %q for key %q", setValue.Type, setValue.Key)
	}
	return values.Set(value.Path(setValue.Key), val)
}
