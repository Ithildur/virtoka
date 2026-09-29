package httpboundary

// ConsoleCookieName returns the ticket cookie name under the configured browser policy.
func (server *Cookies) ConsoleCookieName(id string) string {
	prefix := "virtoka_console_"
	if server.Secure {
		prefix = "__Secure-virtoka_console_"
	}
	return prefix + id
}
