package domain

import "os"

// BusinessTimeZone задаёт календарный день для отчётов и клиентских форм.
func BusinessTimeZone() string {
	if zone := os.Getenv("TZ"); zone != "" {
		return zone
	}
	return "UTC"
}
