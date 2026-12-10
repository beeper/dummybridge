package connector

import (
	"context"
	"errors"
	"strings"

	"go.mau.fi/util/l10n"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
)

const challengeExtractJS = `new Promise(resolve => {
	window.renderCallback = (scheme, sitekey, action, token) => resolve({captcha: [scheme, sitekey, action, token].join(".")})
})`

var errChallengeRequired = bridgev2.WrapErrorInStatus(errors.New("challenge required")).
	WithMessage("Signal requires verification before sending, verify and try again").
	WithErrorReason(event.MessageStatusNetworkError).
	WithIsCertain(true).
	WithSendNotice(true)

var _ bridgev2.ChallengeProvidingNetworkAPI = (*DummyClient)(nil)
var _ status.BridgeStateFiller = (*DummyClient)(nil)

func (dc *DummyClient) FillBridgeState(state status.BridgeState) status.BridgeState {
	if state.StateEvent == status.StateConnected && dc.challengePending.Load() {
		state.StateEvent = status.StateTransientDisconnect
		state.Error = "dummy-challenge-required"
		state.Message = "Signal needs you to complete a verification before some messages can be sent. The bridge is still connected, but some messages will fail to send until you verify."
		if state.Info == nil {
			state.Info = make(map[string]any)
		}
		state.Info[status.InfoKeyChallenge] = true
	}
	return state
}

func (dc *DummyClient) Challenge(ctx context.Context) (bridgev2.LoginProcess, error) {
	if !dc.challengePending.Load() {
		return nil, nil
	}
	return &dummyChallenge{client: dc}, nil
}

type dummyChallenge struct {
	client *DummyClient
}

var _ bridgev2.LoginProcessCookies = (*dummyChallenge)(nil)

func (c *dummyChallenge) step(instructions string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeCookies,
		StepID:       "com.beeper.dummy.challenge.captcha",
		Instructions: l10n.Message{Text: instructions},
		CookiesParams: &bridgev2.LoginCookiesParams{
			URL:        "https://signalcaptchas.org/challenge/generate.html",
			ExtractJS:  challengeExtractJS,
			JSRequired: true,
			Fields: []bridgev2.LoginCookieField{{
				ID:       "captcha",
				Required: true,
				Sources:  []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeSpecial, Name: "captcha"}},
			}},
		},
	}
}

func (c *dummyChallenge) Start(ctx context.Context) (*bridgev2.LoginStep, error) {
	return c.step("Complete the verification to continue messaging on Signal"), nil
}

func (c *dummyChallenge) Cancel() {}

func (c *dummyChallenge) SubmitCookies(ctx context.Context, cookies map[string]string) (*bridgev2.LoginStep, error) {
	captcha := cookies["captcha"]
	if !strings.HasPrefix(captcha, "signal-hcaptcha.") || strings.HasSuffix(captcha, ".REJECT") {
		return c.step("Signal didn't accept the verification, please try again"), nil
	}
	c.client.challengePending.Store(false)
	c.client.UserLogin.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeComplete,
		StepID:       "com.beeper.dummy.challenge.complete",
		Instructions: l10n.Message{Text: "Verification complete, you can now retry the messages that failed to send"},
		CompleteParams: &bridgev2.LoginCompleteParams{
			UserLoginID: c.client.UserLogin.ID,
			UserLogin:   c.client.UserLogin,
		},
	}, nil
}

var ChallengeCommand = &commands.FullHandler{
	Func: func(e *commands.Event) {
		login := e.User.GetDefaultLogin()
		dc := login.Client.(*DummyClient)
		dc.challengePending.Store(len(e.Args) == 0 || e.Args[0] != "off")
		login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
		e.Reply("Challenge pending: %t", dc.challengePending.Load())
	},
	Name: "challenge",
	Help: commands.HelpMeta{
		Description: "Pretend the network asked for a captcha challenge",
		Args:        "[off]",
		Section:     DummyHelpsection,
	},
	RequiresLogin: true,
}
