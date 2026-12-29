package cmd

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
)

var accountLoginCmd = newAccountLoginCmd()

func newAccountLoginCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "login",
		Short: "Authenticate for account-plane operations via browser-based OAuth",
		Long: `Authenticate with the Dynatrace Account Management API using browser-based OAuth.

Opens a browser window to complete login. On success, the account token is stored
in the system keyring (or DTCTL_TOKEN_STORAGE=file fallback) so subsequent
account commands work without DTCTL_ACCOUNT_TOKEN.

The account UUID is resolved from: --account-uuid flag > DTCTL_ACCOUNT_UUID >
context account-uuid. It must be provided by one of these; find it in the
Dynatrace Account Management console (myaccount.dynatrace.com).`,
		Example: `  # Login with explicit account UUID
  dtctl account login --account-uuid xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx

  # Or provide it via the environment
  DTCTL_ACCOUNT_UUID=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx dtctl account login`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			uuidFlag, _ := cmd.Flags().GetString("account-uuid")
			timeout, _ := cmd.Flags().GetDuration("timeout")

			// The account-uuid is written back after the browser wait; configPath
			// pins the file it goes to (see updateConfigFile).
			configPath := configWritePath(cmdContext(cmd))
			cfg, err := loadConfig(cmdContext(cmd))
			if err != nil {
				return err
			}
			contextName := cfg.CurrentContext
			ctx, err := cfg.CurrentContextObj()
			if err != nil {
				return err
			}

			env := auth.DetectEnvironment(ctx.Environment)

			// Resolve UUID: flag > DTCTL_ACCOUNT_UUID > context config.
			accountUUID := resolveUUIDNoDiscovery(cmdContext(cmd), ctx, uuidFlag)
			if accountUUID == "" {
				return fmt.Errorf("account UUID required for environment %q: pass --account-uuid, set DTCTL_ACCOUNT_UUID, or add account-uuid to the current context", extractEnvironmentID(ctx.Environment))
			}

			// Scopes follow the account-level cap, not the context's level.
			oauthConfig := auth.AccountOAuthConfig(env, cfg.EffectiveAccountSafetyLevel(accountUUID), accountUUID)

			// Ensure token storage is available (mirrors auth login).
			if keyringErr := authCheckKeyringFunc(); keyringErr != nil {
				recovered := false
				if strings.Contains(keyringErr.Error(), config.ErrMsgCollectionUnlock) {
					output.FprintInfo(currentStderr(cmdContext(cmd)), "No keyring collection — creating one (you may be prompted for a password)...")
					if initErr := authEnsureKeyringFunc(cmd.Context()); initErr == nil {
						if authCheckKeyringFunc() == nil {
							output.FprintSuccess(currentStderr(cmdContext(cmd)), "Keyring collection created")
							recovered = true
						}
					}
				}
				if !recovered {
					if !offerFileTokenStorage(cmdContext(cmd), keyringErr) {
						return fmt.Errorf("token storage unavailable: %v\n\nSet %s=file to use file-based storage, or run this in a terminal to be asked once", keyringErr, config.EnvTokenStorage)
					}
				}
			}

			// Said before the browser opens, while the login can still be abandoned.
			if cfg.IsLocal() {
				warnAccountTokenNarrowed(currentStderr(cmdContext(cmd)), oauthConfig, accountTokenKeyName(accountUUID))
			}

			output.FprintInfo(currentStderr(cmdContext(cmd)), "Detected environment: %s", env)
			output.FprintInfo(currentStderr(cmdContext(cmd)), "Account UUID: %s", accountUUID)
			output.FprintInfo(currentStderr(cmdContext(cmd)), "Starting account OAuth flow (browser will open)...")

			flow, err := authNewOAuthFlowFunc(oauthConfig)
			if err != nil {
				return fmt.Errorf("failed to initialize OAuth: %w", err)
			}

			flowCtx, cancel := context.WithTimeout(cmdContext(cmd), timeout)
			defer cancel()

			tokens, err := authBrowserFlowFunc(flowCtx, flow)
			if err != nil {
				return fmt.Errorf("authentication failed: %w", err)
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "Authentication successful!")

			tokenManager, err := auth.NewTokenManager(oauthConfig)
			if err != nil {
				return fmt.Errorf("failed to create token manager: %w", err)
			}

			if err := tokenManager.SaveToken(accountTokenKeyName(accountUUID), tokens); err != nil {
				return fmt.Errorf("failed to store tokens: %w", err)
			}

			// Persist the UUID so follow-up commands find the keyring entry without
			// requiring --account-uuid or DTCTL_ACCOUNT_UUID each time.
			// The file is read again, so changes made during the browser wait
			// survive, and written back to the file it was loaded from.
			if ctx.AccountUUID == "" {
				saveErr := updateConfigFile(cmdContext(cmd), configPath, true, func(fresh *config.Config) error {
					nc, err := fresh.GetContext(contextName)
					if err != nil {
						return err
					}
					nc.Context.AccountUUID = accountUUID
					return nil
				})
				if saveErr != nil {
					output.FprintWarning(currentStderr(cmdContext(cmd)), "Could not persist account-uuid to context: %v", saveErr)
				}
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "Account token stored. Run 'dtctl account list token' to verify access.")
			return nil
		},
	}
	c.Flags().String("account-uuid", "", "account UUID (overrides DTCTL_ACCOUNT_UUID and context account-uuid)")
	timeoutFlagVar(c.Flags(), 5*time.Minute, "timeout for the OAuth browser flow")
	return c
}

// warnAccountTokenNarrowed is warnSharedToken for account login in a project
// directory. The account token is stored under the account UUID, so it is
// shared with every login for that account, including one from the global
// config, whose level may request scopes the capped login does not. When the
// stored token carries such scopes, the user is told before it is replaced.
func warnAccountTokenNarrowed(w io.Writer, oauthConfig *auth.OAuthConfig, tokenName string) {
	tm, err := auth.NewTokenManager(oauthConfig)
	if err != nil {
		return
	}
	stored, err := tm.GetTokenInfo(tokenName)
	if err != nil || stored == nil {
		return
	}
	scopes := strings.Fields(stored.Scope)
	if len(scopes) == 0 {
		scopes = tm.CachedScopes(tokenName)
	}
	if len(scopes) == 0 && stored.AccessToken != "" {
		scopes = auth.ExtractJWTScopes(stored.AccessToken)
	}
	hint := "To keep the stored token, log in to this account from outside this directory, or with --config " + shellWord(config.DefaultConfigPath()) + "."
	if len(scopes) == 0 {
		output.FprintWarning(w, "Token %q is already stored, and dtctl cannot tell its scopes. The login replaces it with one requested for safety level %s.", tokenName, oauthConfig.SafetyLevel)
		output.FprintHint(w, "%s", hint)
		return
	}
	var lost []string
	for _, s := range scopes {
		if !slices.Contains(oauthConfig.Scopes, s) && !slices.Contains(lost, s) {
			lost = append(lost, s)
		}
	}
	if len(lost) == 0 {
		return
	}
	output.FprintWarning(w, "Token %q is stored with scopes this login does not request (%s). The login replaces the token, so account commands lose them.", tokenName, strings.Join(lost, ", "))
	output.FprintHint(w, "%s", hint)
}

func init() {
	accountCmd.AddCommand(accountLoginCmd)
}
