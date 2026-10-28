package channel

import (
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"time"
)

// newHTTPClient builds the shared transport: optional outbound proxy
// (渠道级出站代理, research §5.4) and a hard request timeout.
func newHTTPClient(proxy string) (*http.Client, error) {
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns:        16,
		IdleConnTimeout:     60 * time.Second,
	}
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil {
			return nil, err
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}, nil
}

// smtpSendFn abstracts the SMTP transport for tests.
type smtpSendFn func(addr, username, password, from string, to []string, msg []byte) error

// netSMTPSend is the production transport (STARTTLS via net/smtp).
func netSMTPSend(addr, username, password, from string, to []string, msg []byte) error {
	var auth smtp.Auth
	if username != "" {
		host, _, _ := net.SplitHostPort(addr)
		auth = smtp.PlainAuth("", username, password, host)
	}
	return smtp.SendMail(addr, auth, from, to, msg)
}
