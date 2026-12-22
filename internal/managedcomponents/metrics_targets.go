package managedcomponents

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	maxHostMetricsTargets  = 64
	hostMetricsDefaultPort = "9100"
)

var metricsHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// HostMetricsTargets normalizes the exporters outside the cluster that Prometheus
// scrapes, one host or host:port each; the port defaults to the node exporter's.
func HostMetricsTargets(values []string) ([]string, error) {
	var result []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		host, port := value, hostMetricsDefaultPort
		if strings.Contains(value, ":") {
			var err error
			if host, port, err = net.SplitHostPort(value); err != nil {
				return nil, fmt.Errorf("host metrics target %q must be a host or host:port", value)
			}
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 || !metricsHost.MatchString(host) {
			return nil, fmt.Errorf("host metrics target %q must be a host or host:port", value)
		}
		if target := net.JoinHostPort(host, strconv.Itoa(number)); !slices.Contains(result, target) {
			result = append(result, target)
		}
	}
	if len(result) > maxHostMetricsTargets {
		return nil, fmt.Errorf("at most %d host metrics targets are supported", maxHostMetricsTargets)
	}
	return result, nil
}
