include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-openclash
PKG_VERSION:=0.48.002_p1
PKG_MAINTAINER:=vernesong <https://github.com/vernesong/OpenClash>

PKG_BUILD_DIR:=$(BUILD_DIR)/$(PKG_NAME)

include $(INCLUDE_DIR)/package.mk

define Package/$(PKG_NAME)/config
	config PACKAGE_kmod-inet-diag
	default y if PACKAGE_$(PKG_NAME)

	config PACKAGE_luci-compat
	default y if PACKAGE_$(PKG_NAME)

	config PACKAGE_kmod-nft-tproxy
	default y if PACKAGE_firewall4

	config PACKAGE_kmod-ipt-nat
	default y if ! PACKAGE_firewall4

	config PACKAGE_iptables-mod-tproxy
	default y if ! PACKAGE_firewall4

	config PACKAGE_iptables-mod-extra
	default y if ! PACKAGE_firewall4

	config PACKAGE_dnsmasq_full_ipset
	default y if ! PACKAGE_firewall4

	config PACKAGE_dnsmasq_full_nftset
	default y if PACKAGE_firewall4

	config PACKAGE_ipset
	default y if ! PACKAGE_firewall4
endef

define Package/$(PKG_NAME)
	CATEGORY:=LuCI
	SUBMENU:=3. Applications
	TITLE:=LuCI support for clash
	PKGARCH:=all
	DEPENDS:=+dnsmasq-full +bash +curl +ca-bundle +ip-full \
	+ruby +ruby-yaml +kmod-tun +unzip
	MAINTAINER:=vernesong
endef

define Package/$(PKG_NAME)/description
	A LuCI support for clash
endef

define Build/Prepare
	$(CP) $(CURDIR)/root $(PKG_BUILD_DIR)
	$(CP) $(CURDIR)/luasrc $(PKG_BUILD_DIR)
	# Replace the @OPENCLASH_VERSION@ token with the package version (browser asset cache keys).
	sed -i 's|@OPENCLASH_VERSION@|$(PKG_VERSION)|g' $(PKG_BUILD_DIR)/luasrc/openclash.lua $(PKG_BUILD_DIR)/luasrc/view/openclash/*.htm
	$(foreach po,$(wildcard ${CURDIR}/po/zh-cn/*.po), \
		po2lmo $(po) $(PKG_BUILD_DIR)/$(patsubst %.po,%.lmo,$(notdir $(po)));)
	# pristine UCI file new instances start from (TXE-12019)
	cp -f $(PKG_BUILD_DIR)/root/etc/config/openclash $(PKG_BUILD_DIR)/root/usr/share/openclash/res/default.uci
	chmod 0755 $(PKG_BUILD_DIR)/root/etc/init.d/openclash
	chmod -R 0755 $(PKG_BUILD_DIR)/root/usr/share/openclash/
	exit 0
endef

define Build/Configure
endef

define Build/Compile
endef

define Package/$(PKG_NAME)/conffiles
endef

define Package/$(PKG_NAME)/preinst
#! /bin/sh
	# TXE-13744: openclash_hot_install.sh has checked the space and kept the settings
	[ "$$OC_HOT_INSTALL" = 1 ] && exit 0
	# --force-reinstall is a removal and an installation: here, in the prerm and in the postrm it is treated
	# as the upgrade that it is for the user. Not when it finishes an upgrade that was cut short: then the
	# settings are in /etc/openclash.legacy
	for p in $$(pidof opkg); do tr '\0' '\n' < /proc/$$p/cmdline 2>/dev/null | grep -q '^--force[-_]reinstall$$' && [ ! -f /etc/openclash.legacy/complete ] && PKG_UPGRADE=1; done
	# refuse <reason>: an upgrade with plain opkg stops here, before the installed version's postrm
	# deletes the settings. Its prerm may have stopped OpenClash already: start it again after opkg.
	# opkg takes the files that both versions have out of the installed one's list, and leaves it so
	list=/usr/lib/opkg/info/luci-app-openclash.list
	files=$$(cat $$list 2>/dev/null)
	# ours: the prerm of this version or a later one has just kept everything on the disk, and its
	# guard puts that back when opkg ends without having installed. Copies in /tmp are older than that
	ours=""
	[ -f /etc/openclash.keep/plain ] && [ -f /etc/openclash.keep/complete ] && ours=1 && rm -rf /tmp/openclash.bak /tmp/openclash /tmp/openclash_ui /tmp/pac /tmp/openclash_instances.bak
	refuse() {
		echo "luci-app-openclash: upgrade refused, nothing was deleted: $$1" >&2
		[ -n "$$ours" ] && [ -d /etc/openclash.keep/files ] && exit 1
		rm -rf /tmp/openclash.bak /tmp/openclash /tmp/openclash_ui /tmp/pac /tmp/openclash_instances.bak
		(while pidof opkg >/dev/null; do sleep 1; done
		echo "$$files" > $$list.oc_new && [ "$$(cat $$list.oc_new)" = "$$files" ] && mv -f $$list.oc_new $$list || rm -f $$list.oc_new
		for s in /etc/init.d/openclash /etc/init.d/openclash_[1-9]*; do [ -x "$$s" ] && "$$s" enabled && "$$s" start; done) </dev/null >/dev/null 2>&1 &
		exit 1
	}
	# what an interrupted hot install kept is older than the settings that the installed version's
	# scripts copy, and would be put over them
	[ "$$PKG_UPGRADE" = 1 ] && [ -f /etc/openclash.keep/complete ] && [ -z "$$ours" ] && refuse "a hot install was interrupted, finish it with openclash_hot_install.sh (docs/multi-instance.md)"
	if [ "$$PKG_UPGRADE" = 1 ] && [ -f /etc/config/openclash ] && [ ! -f /etc/uci-defaults/luci-openclash ]; then
		# Installed-Size is that of the compressed files, about a third of what they take
		need=$$(awk '/^Installed-Size:/ { print int($$2 * 3 / 1024) }' "$${0%/*}/control" 2>/dev/null)
		# the files below /etc/openclash are kept until the end, here or by the prerm
		had=$$(grep -v '^/etc/openclash/' /usr/lib/opkg/info/luci-app-openclash.list 2>/dev/null | sed "s#^#$$([ ! -d /overlay/upper ] || echo /overlay/upper)#" | tr '\n' '\0' | xargs -0 ls -lnd 2>/dev/null | awk '{ n += $$5 } END { print int(n / 1024) }')
		free=$$(df -kP /etc | awk 'END { print $$(NF-2) + 0 }')
		# legacy: the copy that is made below, of all but the cores
		legacy=/etc/openclash.legacy copies=0
		# what was changed long after an earlier copy is the user's. Not while the settings are the package's
		# own, whatever their date: then that copy is the only one
		if [ -f $$legacy/complete ] && grep -q "^config openclash 'config'" /etc/config/openclash && ! cmp -s /etc/config/openclash /usr/share/openclash/res/default.uci; then
			for f in $$(find /etc/config/openclash* /etc/openclash/custom /etc/openclash/overwrite /etc/openclash/config /etc/openclash_[1-9]*/custom /etc/openclash_[1-9]*/overwrite /etc/openclash_[1-9]*/config -type f 2>/dev/null | tr ' ' '?'); do
				[ "$$(date -r "$$f" +%s)" -gt "$$(($$(date -r $$legacy/complete +%s) + 600))" ] || continue
				rm -rf $$legacy.old && mv $$legacy $$legacy.old
				break
			done
		fi
		[ -n "$$ours" ] || [ -f $$legacy/complete ] || copies=$$({ du -sk /etc/openclash /etc/openclash_[1-9]*; du -sk /etc/openclash/core /etc/openclash_[1-9]*/core | sed 's/^/-/'; } 2>/dev/null | awk '{ n += $$1 } END { print n + 0 }')
		[ "$$((free + $${had:-0}))" -ge "$$(($${need:-0} + copies + 4096))" ] && [ "$$free" -ge "$$((copies + 1024))" ] || refuse "not enough space on the disk: $$free kB free"
	fi
	# the prerm of this version has kept them on the disk
	[ -n "$$ours" ] && exit 0
#!/bin/sh
	# the extra instances (TXE-12019): postrm deletes them, uci-defaults restores this copy
	if [ ! -d "/tmp/openclash_instances.bak" ]; then
		for n in $$(ls /etc/config 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$$/\1/p' | sort -nu); do
			[ -f "/etc/config/openclash_$$n" ] || continue
			mkdir -p "/tmp/openclash_instances.bak/$$n"
			cp -f "/etc/config/openclash_$$n" "/tmp/openclash_instances.bak/$$n/uci"
			[ -d "/etc/openclash_$$n" ] && cp -a "/etc/openclash_$$n" "/tmp/openclash_instances.bak/$$n/home"
			[ -e "/etc/init.d/openclash_$$n" ] && "/etc/init.d/openclash_$$n" enabled && touch "/tmp/openclash_instances.bak/$$n/enabled"
		done
		[ -f "/etc/config/openclash_instances" ] && mkdir -p "/tmp/openclash_instances.bak" && cp -f "/etc/config/openclash_instances" "/tmp/openclash_instances.bak/settings"
	fi
	if [ -f "/etc/config/openclash" ] && [ ! -f "/tmp/openclash.bak" ]; then
		cp -f "/etc/config/openclash" "/tmp/openclash.bak" >/dev/null 2>&1
		cp -rf "/etc/openclash" "/tmp/openclash" >/dev/null 2>&1
		cp -rf "/usr/share/openclash/ui" "/tmp/openclash_ui" >/dev/null 2>&1
		cp -rf "/www/luci-static/resources/openclash/pac" "/tmp/pac" >/dev/null 2>&1
	fi
	# TXE-13744: the installed version's prerm, or the lines above, copied to /tmp without looking
	# whether it fitted. After this its postrm deletes the originals
	if [ "$$PKG_UPGRADE" = 1 ] && [ -f /etc/config/openclash ] && [ ! -f /etc/uci-defaults/luci-openclash ]; then
		# a stop moves cache.db to history
		sums() { (cd "$$1" 2>/dev/null && find . -type f ! -name 'cache.db*' ! -path './history/*' -exec md5sum {} + | sort; cd "$$1" 2>/dev/null && find . -type l -exec ls -l {} + | awk '{ print $$9, $$11 }' | sort); }
		cmp -s /etc/config/openclash /tmp/openclash.bak && [ "$$(sums /etc/openclash)" = "$$(sums /tmp/openclash)" ] || refuse "the settings could not be copied to /tmp"
		for c in /etc/config/openclash_*; do
			n=$${c##*_}
			[ -f "$$c" ] && [ "$$n" -gt 1 ] 2>/dev/null || continue
			cmp -s "$$c" "/tmp/openclash_instances.bak/$$n/uci" && [ "$$(sums "/etc/openclash_$$n")" = "$$(sums "/tmp/openclash_instances.bak/$$n/home")" ] || refuse "the settings of instance $$n could not be copied to /tmp"
		done
		[ ! -f /etc/config/openclash_instances ] || cmp -s /etc/config/openclash_instances /tmp/openclash_instances.bak/settings || refuse "the instance settings could not be copied to /tmp"
		# /tmp is gone after a power cut: the same on the disk. uci-defaults puts it back. One that is there
		# is of an install that was cut short: then the live settings are the package's.
		# keep_home <home> <dir>: a copy, but links to the cores, which are large and never written in place
		keep_home() {
			mkdir "$$2" || return 1
			for f in "$$1"/* "$$1"/.[!.]*; do
				[ -e "$$f" ] || [ -L "$$f" ] || continue
				case "$$f" in */core) cp -al "$$f" "$$2/" ;; *) cp -a "$$f" "$$2/" ;; esac || return 1
			done
			[ "$$(sums "$$1")" = "$$(sums "$$2")" ]
		}
		if [ ! -f $$legacy/complete ]; then
			rm -rf $$legacy
			(umask 077; mkdir -p $$legacy/1) && cp -p /etc/config/openclash $$legacy/1/uci && cmp -s /etc/config/openclash $$legacy/1/uci && keep_home /etc/openclash $$legacy/1/home || { rm -rf $$legacy; refuse "the settings could not be kept on the disk"; }
			for c in /etc/config/openclash_*; do
				n=$${c##*_}
				[ -f "$$c" ] && [ "$$n" -gt 1 ] 2>/dev/null || continue
				mkdir $$legacy/$$n && cp -p "$$c" $$legacy/$$n/uci && cmp -s "$$c" $$legacy/$$n/uci && { [ ! -d "/etc/openclash_$$n" ] || keep_home "/etc/openclash_$$n" $$legacy/$$n/home; } || { rm -rf $$legacy; refuse "the settings of instance $$n could not be kept on the disk"; }
				[ ! -e "/tmp/openclash_instances.bak/$$n/enabled" ] || touch $$legacy/$$n/enabled
			done
			[ ! -f /etc/config/openclash_instances ] || { cp -p /etc/config/openclash_instances $$legacy/settings && cmp -s /etc/config/openclash_instances $$legacy/settings; } || { rm -rf $$legacy; refuse "the instance settings could not be kept on the disk"; }
			touch $$legacy/complete && sync
		fi
	fi
	exit 0
endef

define Package/$(PKG_NAME)/postinst
#!/bin/sh
	exit 0
endef

define Package/$(PKG_NAME)/prerm
#! /bin/sh
	# as in the preinst
	for p in $$(pidof opkg); do tr '\0' '\n' < /proc/$$p/cmdline 2>/dev/null | grep -q '^--force[-_]reinstall$$' && [ ! -f /etc/openclash.legacy/complete ] && PKG_UPGRADE=1; done
	# /etc/openclash.keep/plain is the note for the postrm that this is no removal. One that an earlier install
	# left, which was cut short, is not true for a removal. In doubt, without an opkg, it stays
	[ "$$PKG_UPGRADE" = 1 ] || ! pidof opkg >/dev/null || rm -f /etc/openclash.keep/plain
	# TXE-13744: an upgrade with plain opkg keeps the settings on the disk, and postrm deletes
	# nothing. Without room for that it is refused
	if [ "$$PKG_UPGRADE" = 1 ] && [ -f /usr/share/openclash/openclash_hot_install.sh ]; then
		sh /usr/share/openclash/openclash_hot_install.sh --keep && exit 0
		list=/usr/lib/opkg/info/luci-app-openclash.list
		files=$$(cat $$list 2>/dev/null)
		# default_prerm of OpenWrt removes the boot link in a reinstall, even after this has refused
		on=""; /etc/init.d/openclash enabled && on=1
		(while pidof opkg >/dev/null; do sleep 1; done
		echo "$$files" > $$list.oc_new && [ "$$(cat $$list.oc_new)" = "$$files" ] && mv -f $$list.oc_new $$list || rm -f $$list.oc_new
		[ -n "$$on" ] && /etc/init.d/openclash enable && /etc/init.d/openclash start)</dev/null >/dev/null 2>&1 &
		exit 1
	fi
#!/bin/sh
	# the extra instances (TXE-12019): postrm deletes them, uci-defaults restores this copy
	if [ ! -d "/tmp/openclash_instances.bak" ]; then
		for n in $$(ls /etc/config 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$$/\1/p' | sort -nu); do
			[ -f "/etc/config/openclash_$$n" ] || continue
			mkdir -p "/tmp/openclash_instances.bak/$$n"
			cp -f "/etc/config/openclash_$$n" "/tmp/openclash_instances.bak/$$n/uci"
			[ -d "/etc/openclash_$$n" ] && cp -a "/etc/openclash_$$n" "/tmp/openclash_instances.bak/$$n/home"
			[ -e "/etc/init.d/openclash_$$n" ] && "/etc/init.d/openclash_$$n" enabled && touch "/tmp/openclash_instances.bak/$$n/enabled"
		done
		[ -f "/etc/config/openclash_instances" ] && mkdir -p "/tmp/openclash_instances.bak" && cp -f "/etc/config/openclash_instances" "/tmp/openclash_instances.bak/settings"
	fi
	for n in $$(ls /etc/init.d 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$$/\1/p' | sort -nu); do
		[ -e "/etc/init.d/openclash_$$n" ] && /etc/init.d/openclash_$$n stop 2>/dev/null
	done
	[ -n "$(pidof clash)" ] && /etc/init.d/openclash stop 2>/dev/null
	if [ -f "/etc/config/openclash" ] && [ ! -f "/tmp/openclash.bak" ]; then
		cp -f "/etc/config/openclash" "/tmp/openclash.bak" >/dev/null 2>&1
		cp -rf "/etc/openclash" "/tmp/openclash" >/dev/null 2>&1
		cp -rf "/usr/share/openclash/ui" "/tmp/openclash_ui" >/dev/null 2>&1
		cp -rf "/www/luci-static/resources/openclash/pac" "/tmp/pac" >/dev/null 2>&1
	fi
	exit 0
endef

define Package/$(PKG_NAME)/postrm
#!/bin/sh
	# as in the preinst
	for p in $$(pidof opkg); do tr '\0' '\n' < /proc/$$p/cmdline 2>/dev/null | grep -q '^--force[-_]reinstall$$' && [ ! -f /etc/openclash.legacy/complete ] && PKG_UPGRADE=1; done
	# TXE-13744: an upgrade: uci-defaults of the new version puts the settings back
	[ "$$PKG_UPGRADE" = 1 ] && [ -f /etc/openclash.keep/complete ] && exit 0
	# the same when that opkg has been killed meanwhile, and cannot be seen above: the prerm has noted it, and
	# the guard puts everything back
	[ -f /etc/openclash.keep/plain ] && [ -f /etc/openclash.keep/complete ] && exit 0
	rm -rf /etc/openclash.keep /etc/uci-defaults/00_openclash_keep /etc/openclash.legacy.old
	# the only copy of the settings, when a reinstall is to finish an upgrade that was cut short
	[ ! -f /etc/openclash.legacy/complete ] || echo "luci-app-openclash: the settings from before an unfinished upgrade stay in /etc/openclash.legacy" >&2
	DEFAULT_DNSMASQ_CFGID="$$(uci -q show "dhcp.@dnsmasq[0]" | awk 'NR==1 {split($0, conf, /[.=]/); print conf[2]}' 2>/dev/null)"
	if [ -f "/tmp/etc/dnsmasq.conf.$DEFAULT_DNSMASQ_CFGID" ]; then
	   DNSMASQ_CONF_DIR="$$(awk -F '=' '/^conf-dir=/ {print $2}' "/tmp/etc/dnsmasq.conf.$DEFAULT_DNSMASQ_CFGID" 2>/dev/null)"
	else
	   DNSMASQ_CONF_DIR="/tmp/dnsmasq.d"
	fi
	DNSMASQ_CONF_DIR=$${DNSMASQ_CONF_DIR%*/}
	rm -rf /etc/openclash >/dev/null 2>&1
	for n in $$(ls /etc/config /etc/init.d 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$$/\1/p' | sort -nu); do
		[ -e "/etc/init.d/openclash_$$n" ] && /etc/init.d/openclash_$$n disable >/dev/null 2>&1
		rm -rf "/etc/openclash_$$n" "/etc/config/openclash_$$n" "/etc/init.d/openclash_$$n" "/usr/share/ucitrack/luci-app-openclash_$$n.json" >/dev/null 2>&1
		uci -q delete firewall.openclash_$$n
	done
	rm -rf /etc/config/openclash >/dev/null 2>&1
	rm -f /etc/config/openclash_instances >/dev/null 2>&1
	rm -rf /tmp/openclash.log >/dev/null 2>&1
	rm -rf /tmp/openclash_start.log >/dev/null 2>&1
	rm -rf /tmp/openclash.change >/dev/null 2>&1
	rm -rf /usr/share/openclash >/dev/null 2>&1
	rm -rf /tmp/openclash_version_history.json >/dev/null 2>&1
	rm -rf /tmp/openclash_cdn_info.json >/dev/null 2>&1
	rm -rf /tmp/openclash_tpl_cache >/dev/null 2>&1
	rm -rf ${DNSMASQ_CONF_DIR}/dnsmasq_openclash_custom_domain.conf >/dev/null 2>&1
	rm -rf ${DNSMASQ_CONF_DIR}/dnsmasq_openclash_chnroute_pass.conf >/dev/null 2>&1
	rm -rf ${DNSMASQ_CONF_DIR}/dnsmasq_openclash_chnroute6_pass.conf >/dev/null 2>&1
	rm -rf /tmp/etc/openclash >/dev/null 2>&1
	rm -rf /tmp/openclash_announcement >/dev/null 2>&1
	rm -rf /www/luci-static/resources/openclash >/dev/null 2>&1
	rm -rf /tmp/oix* >/dev/null 2>&1
	rm -f /etc/nginx/conf.d/openclash.conf >/dev/null 2>&1
	rm -f /etc/nginx/conf.d/openclash.locations >/dev/null 2>&1
	[ -x /etc/init.d/nginx ] && /etc/init.d/nginx reload >/dev/null 2>&1
	uci -q delete firewall.openclash
	uci -q commit firewall
	[ -f "/etc/config/ucitrack" ] && {
	uci -q delete ucitrack.@openclash[-1]
	uci -q commit ucitrack
	}
	rm -rf /tmp/luci-indexcache /tmp/luci-indexcache.* /var/luci-indexcache /var/luci-indexcache.* >/dev/null 2>&1
	rm -rf /tmp/luci-modulecache /var/luci-modulecache >/dev/null 2>&1
	exit 0
endef

define Package/$(PKG_NAME)/install
	$(INSTALL_DIR) $(1)/usr/lib/lua/luci/i18n
	$(INSTALL_DATA) $(PKG_BUILD_DIR)/*.*.lmo $(1)/usr/lib/lua/luci/i18n/
	$(CP) $(PKG_BUILD_DIR)/root/* $(1)/
	$(CP) $(PKG_BUILD_DIR)/luasrc/* $(1)/usr/lib/lua/luci/
	# TXE-13744: what openclash_hot_install.sh compares an install with: every file that nothing changes later
	(cd $(1) && find . -type f ! -path './etc/openclash/*' ! -path './etc/config/*' ! -path './etc/uci-defaults/*' ! -path './usr/share/openclash/ui/*' ! -path './usr/share/openclash/backup/*' ! -path './www/luci-static/resources/openclash/pac/*' ! -name files.md5 ! -name openclash_hot_install.sh -exec md5sum {} + | sort -k 2 > usr/share/openclash/files.md5)
	# always the last line: without it the list is cut off
	(cd $(1) && md5sum ./usr/share/openclash/openclash_hot_install.sh >> usr/share/openclash/files.md5)
endef

$(eval $(call BuildPackage,$(PKG_NAME)))
