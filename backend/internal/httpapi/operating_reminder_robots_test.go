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
	}
}
