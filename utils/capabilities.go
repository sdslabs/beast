package utils

// InstanceCapabilities are the only Linux capabilities a checker instance
// keeps; everything else is dropped. Players get root through sudo, so this is
// what root can do inside the box. Compared with Docker's defaults it removes
// MKNOD, NET_RAW, SETFCAP and SETPCAP.
var InstanceCapabilities = []string{
	"CHOWN",
	"DAC_OVERRIDE",
	"FOWNER",
	"FSETID",
	"SETUID",
	"SETGID",
	"KILL",
	"NET_BIND_SERVICE",
	"SYS_CHROOT",
	"AUDIT_WRITE",
}
