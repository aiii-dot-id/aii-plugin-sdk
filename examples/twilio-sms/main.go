package main

import (
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	sdk "github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiosdk"
)

const host = "net.outbound:api.twilio.com:443"

var adapter = sdk.New("com.aiii.examples.twilio-sms")

func init() {
	p := adapter

	p.Describe("describe", sdk.Descriptor{
		Summary: "Name the channel this adapter serves and how it receives",
		Input:   "schemas/describe_in.json",
		Output:  "schemas/describe_out.json",
		Effects: sdk.EffectsReadInternal,
	})
	p.Handle("describe", func(c sdk.Call) (any, error) {
		return sdk.ChannelDescription{Channel: "sms", Receive: "webhook"}.Value(), nil
	})

	p.Describe("send", sdk.Descriptor{
		Summary:      "Send one SMS through Twilio",
		Input:        "schemas/send_in.json",
		Output:       "schemas/send_out.json",
		Effects:      sdk.EffectsWriteExternal,
		Capabilities: []string{host, "ring4.kv"},
	})
	p.Handle("send", send)

	p.Describe("receive", sdk.Descriptor{
		Summary: "Not how this adapter hears: messages arrive by webhook",
		Input:   "schemas/receive_in.json",
		Output:  "schemas/receive_out.json",
		Effects: sdk.EffectsReadInternal,
	})
	p.Handle("receive", func(c sdk.Call) (any, error) {
		return nil, sdk.Fail("OPERATION_NOT_SUPPORTED", "this adapter receives by webhook; describe says so and the host does not poll it")
	})

	p.Describe("sms.inbound", sdk.Descriptor{
		Summary: "Twilio's inbound message webhook, verified by the host",
		Input:   "schemas/inbound_in.json",
		Output:  "schemas/inbound_out.json",
		Effects: sdk.EffectsReadExternal,
	})
	p.Handle("sms.inbound", inbound)

	p.Run()
}

func send(c sdk.Call) (any, error) {
	to, ok := c.Args().String("address")
	if !ok || to == "" {
		return nil, sdk.Fail("OPERATION_ARGUMENT_INVALID", "send requires arguments.address (E.164)")
	}
	body, _ := c.Args().String("body")
	vals, err := sdk.Settings.Load()
	if err != nil {
		return nil, err
	}
	sid, _ := vals.String("account_sid")
	from, _ := vals.String("from_number")
	token, _ := vals.Handle("auth_token")
	if sid == "" || from == "" || token == "" {
		return nil, sdk.Fail("OPERATION_ARGUMENT_INVALID", "account_sid, from_number and the auth_token handle must be set in the plugins view")
	}

	window := sdk.SendWindow{Key: "twilio.sends"}
	v, err := window.Admit(c)
	if err != nil {
		return nil, err
	}
	if !v.OK {
		return nil, v.Refusal("the message was not sent")
	}
	form := url.Values{}
	form.Set("To", to)
	form.Set("From", from)
	form.Set("Body", body)
	res, err := sdk.HTTP.Post(fmt.Sprintf("https://api.twilio.com/2010-04-01/Accounts/%s/Messages.json", sid), &sdk.HTTPOptions{
		Body: form.Encode(), ContentType: "application/x-www-form-urlencoded", AuthProfile: token,
	})
	msgSid, outcome := creationResult(res, err)
	if outcome != nil && !window.Counts(outcome) {
		return nil, outcome
	}
	warning := ""
	if err := window.Record(c, v); err != nil {

		warning = "the send window could not be updated"
	}
	if outcome != nil {
		if warning != "" {
			outcome.Reason += "; " + warning
		}
		return nil, outcome
	}
	effect := res.Effect
	if warning != "" {
		effect = strings.TrimSpace(effect + " " + warning)
	}
	return map[string]any{"receipt": msgSid, "http_status": res.Status, "effect": effect}, nil
}

func creationResult(res sdk.HTTPResult, err error) (string, *sdk.OperationError) {
	if d, ok := sdk.AsDenied(err); ok {
		return "", sdk.Deny(d.ReasonCode, "the host denied "+d.Message+" — grant "+host+" and the auth_token handle in plugins.grants")
	}
	if sdk.EffectUnknown(err) || res.Effect == "unknown" {
		return "", sdk.Fail("NET_EFFECT_UNKNOWN", "the send was written and its outcome is unknown — check before sending again")
	}
	if err != nil && res.Status == 0 && res.Effect == "not-performed" {
		if e, ok := sdk.AsOperationError(err); ok && e.ReasonCode != "NET_REMOTE_OUTCOME_FAILED" {
			return "", e
		}
		return "", sdk.Fail("NET_REMOTE_FAILED", "Twilio was not reached — the message was not sent")
	}

	answer := sdk.Object(res.Body)
	sid, _ := answer.String("sid")
	if err == nil && res.Status == 201 && validMessageSID(sid) && !answer.Has("code") && res.Effect != "not-performed" {
		return sid, nil
	}
	remote, typed := sdk.AsOperationError(err)
	if err == nil || (typed && remote.ReasonCode == "NET_REMOTE_OUTCOME_FAILED") {
		if rejection := twilioRejection(res, answer); rejection != "" {
			return "", sdk.Fail("NET_REMOTE_FAILED", rejection)
		}
	}
	return "", sdk.Fail("NET_EFFECT_UNKNOWN", fmt.Sprintf("no conclusive Twilio message creation or rejection (HTTP status %d) — check before sending again", res.Status))
}

func validMessageSID(sid string) bool {
	if len(sid) != 34 || (sid[:2] != "SM" && sid[:2] != "MM") {
		return false
	}
	var id [16]byte
	_, err := hex.Decode(id[:], []byte(sid[2:]))
	return err == nil
}

func twilioRejection(res sdk.HTTPResult, answer sdk.Object) string {

	switch res.Status {
	case 400, 401, 403, 404, 422, 429:
	default:
		return ""
	}
	code, err := strconv.Atoi(string(answer.Raw("code")))
	message, _ := answer.String("message")
	if err != nil || code < 10000 || code > 99999 || strings.TrimSpace(message) == "" || answer.Has("sid") {
		return ""
	}
	status := string(answer.Raw("status"))

	if status != strconv.Itoa(res.Status) && !(status == "" && res.Status == 400 && code == 21211) {
		return ""
	}
	reason := fmt.Sprintf("Twilio rejected message creation (HTTP %d, code %d)", res.Status, code)
	if res.RetryAfterS != nil {
		reason += fmt.Sprintf("; retry-after %d seconds", *res.RetryAfterS)
	}
	return reason
}

func inbound(c sdk.Call) (any, error) {
	req := sdk.ParseWebhook(c)
	form := req.Form()
	if form["MessageSid"] == "" || form["From"] == "" {
		return nil, sdk.Fail("OPERATION_ARGUMENT_INVALID", "not a Twilio message webhook: MessageSid and From are required")
	}
	return sdk.WebhookResult{
		Arrival:  &sdk.Arrival{ID: form["MessageSid"], From: form["From"], Body: form["Body"]},
		Response: &sdk.WebhookResponse{Status: 200, ContentType: "text/xml", Body: "<Response/>"},
	}.Value(), nil
}

func main() { sdk.MainDescribe() }
