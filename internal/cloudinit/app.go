// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package cloudinit

import (
	"encoding/base64"
	"strings"
)

// appLauncher installs the app's script as a unit and starts it without waiting. The unit runs after cloud-init, so the
// two never fight over the package manager, and the done file keeps a new instance-id from installing the app again.
const appLauncher = `#!/bin/sh
set -e
[ ! -e /var/lib/nebla/app-done ] || exit 0
mkdir -p /var/lib/nebla
umask 077
echo @SCRIPT@ | base64 -d > /var/lib/nebla/app.sh
echo @ENV@ | base64 -d > /var/lib/nebla/app.env
umask 022
cat > /etc/systemd/system/nebla-app.service <<'UNIT'
[Unit]
Description=Nebla app install
After=cloud-final.service network-online.target
Wants=network-online.target
ConditionPathExists=!/var/lib/nebla/app-done

[Service]
Type=oneshot
RemainAfterExit=yes
Environment=HOME=/root
EnvironmentFile=-/var/lib/nebla/app.env
ExecStart=/bin/bash /var/lib/nebla/app.sh
ExecStartPost=/bin/rm -f /var/lib/nebla/app.env
ExecStartPost=/bin/touch /var/lib/nebla/app-done

[Install]
WantedBy=cloud-init.target
UNIT
systemctl daemon-reload
systemctl enable nebla-app.service
systemctl start --no-block nebla-app.service
`

func launcher(script, password string) []byte {
	env := ""
	if password != "" {
		env = "NEBLA_APP_PASSWORD=" + password + "\n"
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	return []byte(strings.NewReplacer("@SCRIPT@", b64(script), "@ENV@", b64(env)).Replace(appLauncher))
}

// seedVendorData is the vendor-data Build writes: the network settings, plus the app's launcher if there is an app.
func (in Input) seedVendorData() ([]byte, error) {
	vd := in.vendorData()
	if in.AppScript == "" {
		return vd, nil
	}
	var parts []part
	if vd != nil {
		parts = append(parts, part{typ: "text/cloud-config", name: "nebla-network.cfg", data: vd})
	}
	return writeMultipart(append(parts, part{typ: "text/x-shellscript", name: "nebla-app.sh", data: launcher(in.AppScript, in.AppPassword)}))
}
