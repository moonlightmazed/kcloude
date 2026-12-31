package main

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"k8s.io/client-go/rest"
)

func newKubeProxyHandler(apiServerURL, bearerToken string, caData []byte) (http.Handler, error) {
	cfg := &rest.Config{
		Host:        strings.TrimRight(strings.TrimSpace(apiServerURL), "/"),
		BearerToken: bearerToken,
		Timeout:     0,
	}
	cfg.TLSClientConfig.CAData = caData
	return newKubeProxyHandlerFromConfig(cfg)
}

func newKubeProxyHandlerFromConfig(cfg *rest.Config) (http.Handler, error) {
	if cfg == nil || strings.TrimSpace(cfg.Host) == "" {
		return nil, &url.Error{Op: "proxy", URL: "", Err: http.ErrNotSupported}
	}
	target, err := url.Parse(strings.TrimRight(cfg.Host, "/"))
	if err != nil || target.Host == "" {
		return nil, err
	}
	transport, err := rest.TransportFor(cfg)
	if err != nil {
		return nil, err
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	proxy.FlushInterval = -1
	proxy.Director = nil
	proxy.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.URL.Path = pr.In.URL.Path
		pr.Out.URL.RawPath = ""
		pr.Out.URL.RawQuery = pr.In.URL.RawQuery
		pr.Out.Host = target.Host
		// Never forward platform tokens or a client-supplied bearer token to
		// the API server. rest.TransportFor injects the Agent's own ServiceAccount
		// token while preserving Impersonate-User/Impersonate-Group headers.
		pr.Out.Header.Del("Authorization")
		pr.Out.Header.Del("X-Internal-Token")
		pr.Out.Header.Del("X-Gateway-Auth")
	}
	return proxy, nil
}
