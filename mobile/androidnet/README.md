# Android interface enumeration for Pion

This nested `github.com/wlynxg/anet` module is a deliberately narrow replacement for the two calls in Pion transport/v5 `stdnet.UpdateInterfaces`. Only the isolated Android binding module selects it. Normal Windows builds keep the repository’s original dependency graph.

* `Interfaces`: public bionic `getifaddrs` and `if_nametoindex`, OS numeric indices and up/running/loopback/broadcast/point-to-point/multicast flags; never synthesize MTU or hardware address.
* `InterfaceAddrsByInterface`: match the current name **and** index. Preserve individual host bits and contiguous kernel mask in `net.IPNet`; scoped IPv6 uses `net.IPAddr` with the real interface name. Empty/non-IP rows represent an existing interface with no address, not a fake address.
* Enumeration, stale interface, scope and malformed netmask errors propagate. All C memory is freed once; returned Go values do not retain libc pointers. Public `getifaddrs` requires API 24+, product builds use API 29.

Under `-tags androidnet_test` host tests exercise the record-to-Go conversion only (no Android APIs or simulated runtime). An Android API29 arm64 compile/link and static ELF inspection verify public libc imports, **not** interface availability on a device. No framework network-state permission is added by this adapter.
