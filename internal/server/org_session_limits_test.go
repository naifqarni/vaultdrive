package server_test

import (
	"regexp"
	"strings"
	"testing"
)

// signInWith signs name in as an app: "web-account@5.0.0" for a browser,
// anything else for a device.
func signInWith(t *testing.T, base *client, name, ver string) (*client, int, J) {
	t.Helper()
	c := &client{t: t, base: base.base, ver: ver, ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36"}
	status, res := c.login(name, "correct horse")
	return c, status, res
}

const webVer, deviceVer = "web-account@5.0.300", "windows-drive@1.10.0"

var limitTokenRE = regexp.MustCompile(`#token=([A-Za-z0-9_-]+)`)

// limitToken is the sign-out token of a "Session limit reached" answer.
// tamperToken changes one character in the middle of a base64url token.
// (Overwriting the end with "AA" left the token as it was whenever it already
// ended in "AA", and the last character carries padding bits a decoder may
// ignore.)
func tamperToken(token string) string {
	i := len(token) / 2
	c := byte('A')
	if token[i] == 'A' {
		c = 'B'
	}
	return token[:i] + string(c) + token[i+1:]
}

func limitToken(t *testing.T, res J) string {
	t.Helper()
	m := limitTokenRE.FindStringSubmatch(res["Error"].(string))
	if m == nil {
		t.Fatalf("no sign-out link in %v", res)
	}
	return m[1]
}

// An organization limits how many browsers one person is signed in on.
// One past it is held: it reads the account, but opening an app answers
// Proton's SESSION_LIMIT_REACHED with a link that signs out the others,
// after which the same session is a full one.
func TestSessionLimitBrowsers(t *testing.T) {
	alice, _, carol, _, st, _ := newOrgWithMembers(t)

	// Only administrators set the limits, and only sensible ones.
	carol.refused("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1}, 403, 2011)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 101}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"MaxDeviceSessions": -1}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"OnlySignedInMayEndOthers": 2}, 422, 2001)
	got := alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1})["SessionPolicy"].(J)
	if got["MaxBrowserSessions"] != 1.0 || got["MaxDeviceSessions"] != 0.0 || got["OnlySignedInMayEndOthers"] != 0.0 {
		t.Fatalf("policy: %v", got)
	}

	// The first browser is in, and the app it opens is the same sign-in.
	first, status, res := signInWith(t, carol, "carol", webVer)
	if status != 200 {
		t.Fatalf("first browser: %v", res)
	}
	sel := first.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
	pull := &client{t: t, base: carol.base, ver: "web-drive@5.0.0"}
	pulled := pull.ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
	drive := carol.as(pulled["UID"].(string), pulled["AccessToken"].(string))
	drive.ok("GET", "/drive/shares", nil)
	// carol's own sign-in from the test setup is a device: it does not count.
	carol.ok("GET", "/drive/shares", nil)

	// The second browser is held.
	second, status, res := signInWith(t, carol, "carol", webVer)
	if status != 200 {
		t.Fatalf("second browser: %v", res)
	}
	second.ok("GET", "/core/v4/users", nil)
	second.ok("GET", "/auth/v4/sessions", nil)
	second.refused("GET", "/drive/shares", nil, 403, 9101)
	second.refused("GET", "/core/v4/members", nil, 403, 9101)
	second.refused("PUT", "/core/v4/settings/theme", J{"Theme": 1}, 403, 9101)
	status, res = second.call("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})
	if status != 422 || res["Code"] != 10406.0 || !strings.Contains(res["Error"].(string), "1 browser") {
		t.Fatalf("fork of a held sign-in: %d %v", status, res)
	}
	token := limitToken(t, res)

	// The token only works from the session it was given to.
	first.refused("DELETE", "/auth/v4/sessions/external/"+token, nil, 422, 2011)
	second.refused("DELETE", "/auth/v4/sessions/external/"+tamperToken(token), nil, 422, 2011)

	// "Sign out of all other devices": the first browser and its app end,
	// the device session stays, and the held one is a full session now.
	second.ok("DELETE", "/auth/v4/sessions/external/"+token, nil)
	first.refused("GET", "/core/v4/users", nil, 401, 401)
	drive.refused("GET", "/drive/shares", nil, 401, 401)
	carol.ok("GET", "/drive/shares", nil)
	second.ok("GET", "/drive/shares", nil)
	second.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})

	// Ending one in Security, Sessions works too: a third browser is held
	// until the second is signed out from it.
	third, _, _ := signInWith(t, carol, "carol", webVer)
	third.refused("GET", "/drive/shares", nil, 403, 9101)
	third.ok("DELETE", "/auth/v4/sessions/"+second.uid, nil)
	third.ok("GET", "/drive/shares", nil)

	// A held sign-in nobody completes ends.
	fourth, _, _ := signInWith(t, carol, "carol", webVer)
	fourth.refused("GET", "/drive/shares", nil, 403, 9101)
	if _, err := st.DB.Exec(`UPDATE sessions SET created=created-3600 WHERE uid=?`, fourth.uid); err != nil {
		t.Fatal(err)
	}
	fourth.refused("GET", "/core/v4/users", nil, 401, 401)

	// Lifting the limit lets everyone in.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 0})
	fifth, _, _ := signInWith(t, carol, "carol", webVer)
	fifth.ok("GET", "/drive/shares", nil)
}

// Devices past the limit are refused at sign-in, with words the apps show;
// a desktop app signing in through the browser gets the browser's page.
func TestSessionLimitDevices(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxDeviceSessions": 1})

	// carol's test sign-in is a device already.
	_, status, res := signInWith(t, carol, "carol", deviceVer)
	if status != 422 || res["Code"] != 10406.0 || strings.Contains(res["Error"].(string), "token") {
		t.Fatalf("second device: %d %v", status, res)
	}
	web, status, _ := signInWith(t, carol, "carol", webVer)
	if status != 200 {
		t.Fatal("a browser is not a device")
	}
	web.ok("GET", "/drive/shares", nil)
	status, res = web.call("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "windows-drive", "Independent": 1})
	if status != 422 || res["Code"] != 10406.0 {
		t.Fatalf("desktop fork past the limit: %d %v", status, res)
	}
	web.ok("DELETE", "/auth/v4/sessions/external/"+limitToken(t, res), nil)
	carol.refused("GET", "/core/v4/users", nil, 401, 401)
	web.ok("GET", "/drive/shares", nil)
	sel := web.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "windows-drive", "Independent": 1})["Selector"].(string)
	desktop := &client{t: t, base: carol.base, ver: deviceVer}
	pulled := desktop.ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
	carol.as(pulled["UID"].(string), pulled["AccessToken"].(string)).ok("GET", "/drive/shares", nil)
	// That desktop app is the one device now.
	if _, status, _ := signInWith(t, carol, "carol", deviceVer); status != 422 {
		t.Fatal("the desktop app does not count as a device")
	}
}

// With OnlySignedInMayEndOthers, a new sign-in past the limit cannot make
// room: it is refused, unless it is an administrator's, which is held so
// that no setting locks every administrator out.
func TestSessionLimitOnlySignedInMayEnd(t *testing.T) {
	alice, bob, carol, _, _, _ := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1, "OnlySignedInMayEndOthers": 1})
	first, _, _ := signInWith(t, carol, "carol", webVer)
	_, status, res := signInWith(t, carol, "carol", webVer)
	if status != 422 || res["Code"] != 10406.0 || strings.Contains(res["Error"].(string), "token") {
		t.Fatalf("refused browser: %d %v", status, res)
	}
	first.ok("GET", "/drive/shares", nil)

	signInWith(t, bob, "bob", webVer)
	held, status, _ := signInWith(t, bob, "bob", webVer)
	if status != 200 {
		t.Fatal("an administrator was refused")
	}
	held.refused("GET", "/drive/shares", nil, 403, 9101)
	_, res = held.call("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive"})
	held.ok("DELETE", "/auth/v4/sessions/external/"+limitToken(t, res), nil)
	held.ok("GET", "/drive/shares", nil)
}

// A member can be exempt from the limits, or have their own.
func TestSessionLimitMemberRules(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1})
	carol.refused("PUT", "/core/v4/organizations/session-policy/members/m-carol", J{"Exempt": 1}, 403, 2011)
	alice.refused("PUT", "/core/v4/organizations/session-policy/members/nobody", J{"Exempt": 1}, 422, 2501)
	alice.refused("PUT", "/core/v4/organizations/session-policy/members/m-carol", J{"MaxBrowserSessions": 101}, 422, 2001)
	alice.ok("PUT", "/core/v4/organizations/session-policy/members/m-carol", J{"Exempt": 1})
	for range 3 {
		c, _, _ := signInWith(t, carol, "carol", webVer)
		c.ok("GET", "/drive/shares", nil)
	}
	// Their own limit, 3, replaces the organization's 1: they have 3.
	alice.ok("PUT", "/core/v4/organizations/session-policy/members/m-carol", J{"Exempt": 0, "MaxBrowserSessions": 3})
	rules := alice.ok("GET", "/core/v4/organizations/session-policy/members", nil)["MemberRules"].([]any)
	if len(rules) != 1 || rules[0].(J)["MaxBrowserSessions"] != 3.0 || rules[0].(J)["Exempt"] != 0.0 || rules[0].(J)["MaxDeviceSessions"] != -1.0 {
		t.Fatalf("rules: %v", rules)
	}
	held, _, _ := signInWith(t, carol, "carol", webVer)
	held.refused("GET", "/drive/shares", nil, 403, 9101)
	alice.ok("DELETE", "/core/v4/organizations/session-policy/members/m-carol", nil)
	if n := len(alice.ok("GET", "/core/v4/organizations/session-policy/members", nil)["MemberRules"].([]any)); n != 0 {
		t.Fatalf("%d rules left", n)
	}
}

// A held sign-in is only decided after the second factor: before it, the
// session list stays out of reach.
func TestSessionLimitAfterSecondFactor(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	step := totpStep()
	secret, _ := enableTOTP(t, carol, step-1)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1})
	first, _, _ := signInWith(t, carol, "carol", webVer)
	first.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)})
	first.ok("GET", "/drive/shares", nil)

	second, status, res := signInWith(t, carol, "carol", webVer)
	if status != 200 || !hasScope(res, "twofactor") {
		t.Fatalf("second sign-in: %d %v", status, res)
	}
	second.refused("GET", "/auth/v4/sessions", nil, 403, 9101)
	second.refused("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive"}, 403, 9101)
	second.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)})
	second.ok("GET", "/auth/v4/sessions", nil)
	second.refused("GET", "/drive/shares", nil, 403, 9101)
}

// Administrators get shorter sessions by default (NIST SP 800-63B-4 AAL3:
// 15 minutes idle, 12 hours), never longer than the members'.
func TestSessionLimitAdminTimeouts(t *testing.T) {
	alice, bob, carol, _, st, _ := newOrgWithMembers(t)
	got := alice.ok("GET", "/core/v4/organizations/session-policy", nil)["SessionPolicy"].(J)
	if got["DefaultAdminIdleTimeoutMinutes"] != 15.0 || got["DefaultAdminMaxSessionHours"] != 12.0 ||
		got["EffectiveAdminIdleTimeoutMinutes"] != 15.0 || got["EffectiveAdminMaxSessionHours"] != 12.0 {
		t.Fatalf("admin defaults: %v", got)
	}
	idle := func(c *client, seconds int) {
		t.Helper()
		if _, err := st.DB.Exec(`UPDATE sessions SET created=created-?1, last_seen=last_seen-?1, rotated_at=rotated_at-?1 WHERE uid=?2`, seconds, c.uid); err != nil {
			t.Fatal(err)
		}
	}
	idle(bob, 20*60)
	idle(carol, 20*60)
	bob.refused("GET", "/core/v4/users", nil, 401, 401)
	carol.ok("GET", "/core/v4/users", nil)

	// Their own rule, still capped by the members'.
	got = alice.ok("PUT", "/core/v4/organizations/session-policy", J{"IdleTimeoutMinutes": 30, "AdminIdleTimeoutMinutes": 120, "AdminMaxSessionHours": 2})["SessionPolicy"].(J)
	if got["EffectiveAdminIdleTimeoutMinutes"] != 30.0 || got["EffectiveAdminMaxSessionHours"] != 2.0 || got["AdminIdleTimeoutMinutes"] != 120.0 {
		t.Fatalf("admin rule: %v", got)
	}
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"AdminIdleTimeoutMinutes": 1}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/session-policy", J{"AdminMaxSessionHours": 999999}, 422, 2001)
}

// An administrator sees a member's sign-ins, each browser or device once,
// and signing one out ends every app it opened.
func TestMemberSignIns(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	web, _, _ := signInWith(t, carol, "carol", webVer)
	sel := web.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
	pulled := (&client{t: t, base: carol.base, ver: "web-drive@5.0.0"}).ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
	drive := carol.as(pulled["UID"].(string), pulled["AccessToken"].(string))

	carol.refused("GET", "/core/v4/members/m-carol/sign-ins", nil, 403, 2011)
	carol.refused("GET", "/members/m-carol/sign-ins", nil, 403, 2011)
	if n := len(alice.ok("GET", "/members/m-carol/sign-ins", nil)["SignIns"].([]any)); n != 2 {
		t.Fatalf("sign-ins on the older path: %d", n)
	}
	res := alice.ok("GET", "/core/v4/members/m-carol/sign-ins", nil)
	list := res["SignIns"].([]any)
	if len(list) != 2 {
		t.Fatalf("sign-ins: %v", list)
	}
	browser, device := list[0].(J), list[1].(J)
	if browser["ID"] != web.uid {
		browser, device = device, browser
	}
	if browser["Kind"] != "Browser" || browser["Sessions"] != 2.0 || browser["DeviceName"] != "Chrome on Windows" || browser["ID"] != web.uid {
		t.Fatalf("browser sign-in: %v", browser)
	}
	if device["Kind"] != "Device" || device["ID"] != carol.uid {
		t.Fatalf("device sign-in: %v", device)
	}
	// Signing out the app's session ends the browser's sign-in.
	alice.ok("DELETE", "/core/v4/members/m-carol/sessions/"+drive.uid, nil)
	web.refused("GET", "/core/v4/users", nil, 401, 401)
	drive.refused("GET", "/core/v4/users", nil, 401, 401)
	carol.ok("GET", "/core/v4/users", nil)
	if n := len(alice.ok("GET", "/core/v4/members/m-carol/sign-ins", nil)["SignIns"].([]any)); n != 1 {
		t.Fatalf("%d sign-ins left", n)
	}
}

// Someone with only the password cannot fill the limit: sign-ins waiting
// for their second factor do not count.
func TestSessionLimitWaitingSignInsDoNotCount(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	step := totpStep()
	secret, _ := enableTOTP(t, carol, step-1)
	// carol's setup session is one device already.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1, "MaxDeviceSessions": 2, "OnlySignedInMayEndOthers": 1})
	for _, ver := range []string{webVer, webVer, deviceVer, deviceVer} {
		if _, status, res := signInWith(t, carol, "carol", ver); status != 200 || !hasScope(res, "twofactor") {
			t.Fatalf("attacker sign-in %s: %d %v", ver, status, res)
		}
	}
	web, status, _ := signInWith(t, carol, "carol", webVer)
	if status != 200 {
		t.Fatal("the owner's browser was refused")
	}
	web.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)})
	web.ok("GET", "/drive/shares", nil)
	device, status, _ := signInWith(t, carol, "carol", deviceVer)
	if status != 200 {
		t.Fatal("the owner's device was refused")
	}
	device.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)})
	device.ok("GET", "/drive/shares", nil)
}

// A fork that starts a new sign-in, whatever its pusher said it was for,
// must fit the limit of the app that pulls it.
func TestSessionLimitForkPull(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1, "MaxDeviceSessions": 1})
	web, _, _ := signInWith(t, carol, "carol", webVer)
	pull := func(body J, ver string) (int, J) {
		sel := web.ok("POST", "/auth/v4/sessions/forks", body)["Selector"].(string)
		return (&client{t: t, base: carol.base, ver: ver}).call("GET", "/auth/v4/sessions/forks/"+sel, nil)
	}
	for _, tc := range []struct {
		body J
		ver  string
	}{
		{J{"Payload": "", "ChildClientID": "web-account", "Independent": 1}, webVer},
		{J{"Payload": "", "ChildClientID": "web-account", "Independent": 1}, deviceVer},
		{J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0}, deviceVer},
	} {
		if status, res := pull(tc.body, tc.ver); status != 422 || res["Code"] != 10406.0 {
			t.Fatalf("fork %v pulled as %s: %d %v", tc.body, tc.ver, status, res)
		}
	}
	// A browser's own app joins its sign-in.
	if status, res := pull(J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0}, "web-drive@5.0.0"); status != 200 {
		t.Fatalf("the browser's app: %d %v", status, res)
	}
}

// A held sign-in may not sign others out once the organization only lets
// sessions that were already signed in do that.
func TestSessionLimitHeldSignOutFollowsPolicy(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1})
	first, _, _ := signInWith(t, carol, "carol", webVer)
	held, _, _ := signInWith(t, carol, "carol", webVer)
	_, res := held.call("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive"})
	token := limitToken(t, res)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"OnlySignedInMayEndOthers": 1})
	held.refused("DELETE", "/auth/v4/sessions/"+first.uid, nil, 403, 9101)
	held.refused("DELETE", "/auth/v4/sessions", nil, 403, 9101)
	held.refused("DELETE", "/auth/v4/sessions/external/"+token, nil, 403, 9101)
	held.refused("GET", "/auth/v4/sessions/external/"+token, nil, 422, 2011)
	held.refused("DELETE", "/auth/v4/sessions/external/"+token+"/"+first.uid, nil, 403, 9101)
	first.ok("GET", "/drive/shares", nil)
}

// Sign-ins let in at the password step are counted again once their
// second factor is in: two waiting at once cannot both take the last place.
func TestSessionLimitCountedAgainAfterSecondFactor(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	step := totpStep()
	secret, _ := enableTOTP(t, carol, step-1)
	// carol's own session (a device) is one.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxDeviceSessions": 2, "MaxBrowserSessions": 1})
	a, status, _ := signInWith(t, carol, "carol", deviceVer)
	b, status2, _ := signInWith(t, carol, "carol", deviceVer)
	if status != 200 || status2 != 200 {
		t.Fatalf("password step: %d %d", status, status2)
	}
	a.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)})
	a.ok("GET", "/drive/shares", nil)
	// The second device no longer fits: refused, and its session ended.
	b.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)}, 422, 10406)
	b.refused("GET", "/core/v4/users", nil, 401, 401)

}

// An administrator's browser past the limit is held after the second
// factor, never refused.
func TestSessionLimitAdminHeldAfterSecondFactor(t *testing.T) {
	alice, bob, _, _, _, _ := newOrgWithMembers(t)
	step := totpStep()
	secret, _ := enableTOTP(t, bob, step-1)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1})
	w1, _, _ := signInWith(t, bob, "bob", webVer)
	w2, _, _ := signInWith(t, bob, "bob", webVer)
	// Both sign-ins can share a creation second, so their order in the
	// list is not fixed: count the two waiting ones rather than read list[0].
	list := alice.ok("GET", "/core/v4/members/m-bob/sign-ins", nil)["SignIns"].([]any)
	waiting := 0
	for _, s := range list {
		if s.(J)["Waiting"] == 1.0 {
			waiting++
		}
	}
	if waiting != 2 {
		t.Fatalf("waiting sign-ins are not shown as such: %v", list)
	}
	w1.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)})
	w2.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)})
	w1.ok("GET", "/drive/shares", nil)
	w2.refused("GET", "/drive/shares", nil, 403, 9101)
}

// Only a browser's forks for its own web apps join its sign-in: a device's
// fork, or a fork for a device app, is a sign-in of its own.
func TestSessionLimitForksJoinOnlyInBrowsers(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	// carol's own session (a device) is one.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 1, "MaxDeviceSessions": 2})
	web, _, _ := signInWith(t, carol, "carol", webVer)
	pull := func(from *client, child, ver string) (int, J) {
		sel := from.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": child, "Independent": 0})["Selector"].(string)
		return (&client{t: t, base: carol.base, ver: ver}).call("GET", "/auth/v4/sessions/forks/"+sel, nil)
	}
	// The browser's fork for a device app, pulled as a web app: its own
	// sign-in, past the browser limit.
	if status, res := pull(web, "windows-drive", "web-drive@5.0.0"); status != 422 || res["Code"] != 10406.0 {
		t.Fatalf("browser fork for a device app: %d %v", status, res)
	}
	web.ok("DELETE", "/auth/v4", nil)
	dev, _, _ := signInWith(t, carol, "carol", deviceVer)
	dev.ok("GET", "/drive/shares", nil)
	if status, res := pull(dev, "windows-drive", deviceVer); status != 422 || res["Code"] != 10406.0 {
		t.Fatalf("device fork: %d %v", status, res)
	}
	// Pulled by a web app, it is a browser sign-in of its own: the one
	// browser allowed, then no more.
	if status, res := pull(dev, "web-drive", "web-drive@5.0.0"); status != 200 {
		t.Fatalf("device fork pulled by a web app: %d %v", status, res)
	}
	if status, res := pull(dev, "web-drive", "web-drive@5.0.0"); status != 422 || res["Code"] != 10406.0 {
		t.Fatalf("second device fork pulled by a web app: %d %v", status, res)
	}
}

// An administrator signs a member out from the sign-ins list by its ID,
// even once the sign-in's first session has ended; only an Owner signs
// another administrator out.
func TestMemberSignOutBySignIn(t *testing.T) {
	alice, bob, carol, _, st, _ := newOrgWithMembers(t)
	web, _, _ := signInWith(t, carol, "carol", webVer)
	sel := web.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
	pulled := (&client{t: t, base: carol.base, ver: "web-drive@5.0.0"}).ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
	drive := carol.as(pulled["UID"].(string), pulled["AccessToken"].(string))
	if _, err := st.SystemQ("test").Exec(`DELETE FROM sessions WHERE uid=?`, web.uid); err != nil {
		t.Fatal(err)
	}
	drive.ok("GET", "/core/v4/users", nil)
	alice.ok("DELETE", "/core/v4/members/m-carol/sessions/"+web.uid, nil)
	drive.refused("GET", "/core/v4/users", nil, 401, 401)
	alice.refused("DELETE", "/core/v4/members/m-carol/sessions/"+web.uid, nil, 422, 2501)

	var aliceID string
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&aliceID); err != nil {
		t.Fatal(err)
	}
	// bob, a User Admin, is not an Owner.
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_role_assignments(member_id,role_id,created) VALUES('m-bob','predefined-user-admin',1)`); err != nil {
		t.Fatal(err)
	}
	bob.refused("DELETE", "/core/v4/members/"+aliceID+"/sessions/"+alice.uid, nil, 403, 2011)
	bob.refused("DELETE", "/members/"+aliceID+"/sessions", nil, 403, 2011)
	alice.ok("GET", "/core/v4/users", nil)
	alice.ok("DELETE", "/members/m-bob/sessions", nil)
	alice.ok("DELETE", "/members/me/sessions", nil)
	alice.ok("GET", "/core/v4/users", nil)
}

// The "Session limit reached" page lists the other browsers that take a
// place, and signs out just the one the person picks.
func TestSessionLimitChooseOne(t *testing.T) {
	alice, _, carol, _, _, _ := newOrgWithMembers(t)
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"MaxBrowserSessions": 2})
	first, _, _ := signInWith(t, carol, "carol", webVer)
	second, _, _ := signInWith(t, carol, "carol", webVer)
	first.ok("GET", "/drive/shares", nil)
	second.ok("GET", "/drive/shares", nil)
	held, _, _ := signInWith(t, carol, "carol", webVer)
	_, res := held.call("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive"})
	token := limitToken(t, res)
	if msg := res["Error"].(string); strings.Contains(msg, "Account settings") {
		t.Fatalf("message still sends the person elsewhere: %s", msg)
	}

	// Only from the session the token was given to.
	first.refused("GET", "/auth/v4/sessions/external/"+token, nil, 422, 2011)
	list := held.ok("GET", "/auth/v4/sessions/external/"+token, nil)
	signIns := list["SignIns"].([]any)
	if list["Kind"] != "Browser" || list["Limit"] != 2.0 || len(signIns) != 2 {
		t.Fatalf("list: %v", list)
	}
	for _, g := range signIns {
		if g.(J)["ID"] == held.uid || g.(J)["DeviceName"] != "Chrome on Windows" {
			t.Fatalf("listed: %v", g)
		}
	}
	// carol's own device session is not a browser: it can't be picked.
	held.refused("DELETE", "/auth/v4/sessions/external/"+token+"/"+carol.uid, nil, 422, 2501)
	held.refused("DELETE", "/auth/v4/sessions/external/"+token+"/"+held.uid, nil, 422, 2501)
	first.refused("DELETE", "/auth/v4/sessions/external/"+token+"/"+second.uid, nil, 422, 2011)

	held.ok("DELETE", "/auth/v4/sessions/external/"+token+"/"+first.uid, nil)
	first.refused("GET", "/core/v4/users", nil, 401, 401)
	second.ok("GET", "/drive/shares", nil)
	carol.ok("GET", "/drive/shares", nil)
	held.ok("GET", "/drive/shares", nil)
	held.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive", "Independent": 0})

	// With "only signed-in sessions may sign others out", a held sign-in
	// neither lists nor picks.
	alice.ok("PUT", "/core/v4/organizations/session-policy", J{"OnlySignedInMayEndOthers": 1, "MaxBrowserSessions": 1})
	// An administrator's browser is held, never refused: alice has two.
	a2, _, _ := signInWith(t, alice, "alice", webVer)
	a3, _, _ := signInWith(t, alice, "alice", webVer)
	a2.ok("GET", "/drive/shares", nil)
	_, res = a3.call("POST", "/auth/v4/sessions/forks", J{"Payload": "", "ChildClientID": "web-drive"})
	at := limitToken(t, res)
	a3.ok("GET", "/auth/v4/sessions/external/"+at, nil)
}
