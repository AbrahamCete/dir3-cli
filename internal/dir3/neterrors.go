package dir3

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/url"
	"strings"
)

func isMalformedRedirectError(err error) bool {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		msg := strings.ToLower(urlErr.Err.Error())
		if strings.Contains(msg, "location") || strings.Contains(msg, "invalid url escape") ||
			strings.Contains(msg, "missing protocol scheme") || strings.Contains(msg, "invalid port") {
			return true
		}
	}
	return false
}

func isPermanentTLSError(err error) bool {
	var (
		unknownAuth x509.UnknownAuthorityError
		certInvalid x509.CertificateInvalidError
		hostErr     x509.HostnameError
		sysRootsErr x509.SystemRootsError
		constrErr   x509.ConstraintViolationError
		recHdrErr   tls.RecordHeaderError
		alertErr    tls.AlertError
		certVerErr  *tls.CertificateVerificationError
	)
	if errors.As(err, &unknownAuth) || errors.As(err, &certInvalid) || errors.As(err, &hostErr) ||
		errors.As(err, &sysRootsErr) || errors.As(err, &constrErr) || errors.As(err, &recHdrErr) ||
		errors.As(err, &alertErr) || errors.As(err, &certVerErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "http: server gave http response to https client") ||
		strings.Contains(msg, "first record does not look like a tls handshake") ||
		strings.Contains(msg, "remote error: tls:") ||
		strings.Contains(msg, "local error: tls:") ||
		strings.Contains(msg, "tls: ")
}
