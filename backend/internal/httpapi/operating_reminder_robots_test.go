package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOperatingReminderRobotProtocol(t *testing.T) {
	token := "12345678-1234-1234-1234-123456789012"
	for _, c := range []struct{ channel, url, secret, field string }{{"feishu", "https://open.feishu.cn/open-apis/bot/v2/hook/" + token, "secret", "code"}, {"wecom", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + token, "", "errcode"}} {
		for _, bad := range []string{c.url + "#frag", c.url + "&foo=1", "http" + strings.TrimPrefix(c.url, "https"), "https://user@" + strings.TrimPrefix(c.url, "https://"), strings.Replace(c.url, token, "%31"+token[1:], 1)} {
			if _, e := parseRobotCredential(c.channel, bad, c.secret); e == nil {
				t.Fatal("unsafe webhook accepted")
			}
		}
		v, e := parseRobotCredential(c.channel, c.url, c.secret)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(v)
		calls := 0
		st := sendRobot(context.Background(), c.channel, string(b), "经营提醒", reminderRoundTripper(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != c.url || r.Method != "POST" {
				t.Fatal("unexpected request")
			}
			var body map[string]any
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Fatal(e)
			}
			if c.channel == "feishu" {
				if body["msg_type"] != "text" || body["timestamp"] != "1700000000" || body["sign"] != "fiWS2+gh28DOydAv7hzONH/mDn9+b1Y4Y5ivXWXy8vA=" {
					t.Fatal("signature payload missing")
				}
			} else if body["msgtype"] != "text" {
				t.Fatal("wrong text payload")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"` + c.field + `":0}`))}, nil
		}), time.Unix(1700000000, 0))
		if st != "accepted" || calls != 1 {
			t.Fatal("response contract")
		}
		for _, r := range []struct {
			code       int
			body, want string
		}{
			{200, `{"` + c.field + `":1}`, "rejected"}, {200, `{"` + c.field + `":"0"}`, "unknown"}, {302, `{"` + c.field + `":0}`, "unknown"},
		} {
			calls := 0
			got := sendRobot(context.Background(), c.channel, string(b), "经营提醒", reminderRoundTripper(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: r.code, Header: http.Header{"Location": {"https://example.invalid/token"}}, Body: io.NopCloser(strings.NewReader(r.body))}, nil
			}), time.Unix(1700000000, 0))
			if got != r.want || calls != 1 {
				t.Fatalf("robot outcome %s calls=%d, want %s", got, calls, r.want)
			}
		}
	}
}
