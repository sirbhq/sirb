package cloud

import "strings"

func indent(s, pad string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}

// UserData is the cloud-init that presets the Machine's ssh host key, so its
// key is known before the first connection, and installs what sirb needs.
func UserData(hostPriv, hostPub, user string) string {
	var b strings.Builder
	b.WriteString("#cloud-config\n")
	b.WriteString("ssh_deletekeys: true\n")
	b.WriteString("ssh_keys:\n")
	b.WriteString("  ed25519_private: |\n" + indent(hostPriv, "    ") + "\n")
	b.WriteString("  ed25519_public: " + strings.TrimSpace(hostPub) + "\n")
	b.WriteString("package_update: true\npackages:\n  - git\n  - tmux\n")
	if user == "sirb" {
		b.WriteString("users:\n  - default\n  - name: sirb\n    shell: /bin/bash\n    sudo: ALL=(ALL) NOPASSWD:ALL\n")
	}
	return b.String()
}
