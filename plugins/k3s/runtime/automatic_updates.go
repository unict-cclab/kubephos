package k3s

import "strconv"

// automaticUpdatesOffCommand stops Ubuntu's daily package updates on a cluster node, and
// waits up to waitSeconds for one that already started: interrupting it could leave packages
// half installed.
//
// A node starts from its template, so its first boot updates every package released since.
// When the nodes of several clusters do it together, their disks become too slow for etcd and
// the installation fails. Later, an update in the middle of an experiment changes its
// measures and can restart containerd. The nodes are updated by building a new template.
func automaticUpdatesOffCommand(waitSeconds int) string {
	return "sudo -n sh -c " + shellQuote(`systemctl disable --now apt-daily.timer apt-daily-upgrade.timer >/dev/null 2>&1 || true
waited=0
while systemctl is-active apt-daily.service apt-daily-upgrade.service 2>/dev/null | grep -qxE "active|activating|deactivating|reloading"; do
  if [ "$waited" -ge `+strconv.Itoa(waitSeconds)+` ]; then break; fi
  sleep 5
  waited=$((waited + 5))
done`)
}
