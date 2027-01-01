# The openclash-office package (docs/office-network.md). Optional: luci-app-openclash does
# not depend on it, and installing it starts nothing.
#
# It is built with the Go of the build machine (1.26 or later on PATH), not the SDK's: the
# binaries are static, so nothing of the SDK's toolchain goes into them.
include $(TOPDIR)/rules.mk

PKG_NAME:=openclash-office
PKG_VERSION:=0.1.0
PKG_RELEASE:=1
PKG_LICENSE:=MIT
PKG_LICENSE_FILES:=

include $(INCLUDE_DIR)/package.mk

OC_GOARCH:=$(patsubst x86_64,amd64,$(patsubst aarch64,arm64,$(ARCH)))
# already linked without symbols; the SDK's strip can damage Go binaries
STRIP:=:
RSTRIP:=:

define Package/$(PKG_NAME)
	SECTION:=net
	CATEGORY:=Network
	TITLE:=One network and OpenClash instance per engineer
	DEPENDS:=@(x86_64||aarch64) +luci-app-openclash +ca-bundle \
		+ip-full +kmod-nft-tproxy +kmod-nf-conntrack-netlink +kmod-nft-nat \
		+kmod-nft-connlimit
	USERID:=ocportal:ocportal
endef

define Package/$(PKG_NAME)/description
	Gives each engineer a VLAN with its own OpenClash instance. Off until an administrator
	turns it on.
endef

define Package/$(PKG_NAME)/conffiles
/etc/config/oc-office
endef

define Build/Prepare
	mkdir -p $(PKG_BUILD_DIR)
	$(CP) $(CURDIR)/go.mod $(CURDIR)/go.sum $(CURDIR)/cmd $(CURDIR)/internal $(CURDIR)/files $(PKG_BUILD_DIR)/
endef

define Build/Configure
endef

define Build/Compile
	cd $(PKG_BUILD_DIR) && CGO_ENABLED=0 GOOS=linux GOARCH=$(OC_GOARCH) GOFLAGS=-mod=readonly \
		go build -trimpath -buildvcs=false -ldflags '-s -w' -o $(PKG_BUILD_DIR)/bin/ \
		./cmd/oc-officed ./cmd/oc-office ./cmd/oc-portal
endef

define Package/$(PKG_NAME)/install
	$(INSTALL_DIR) $(1)/usr/sbin $(1)/etc/init.d $(1)/etc/config $(1)/lib/upgrade/keep.d
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/bin/oc-officed $(PKG_BUILD_DIR)/bin/oc-office $(PKG_BUILD_DIR)/bin/oc-portal $(1)/usr/sbin/
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/files/oc-office.init $(1)/etc/init.d/oc-office
	$(INSTALL_CONF) $(PKG_BUILD_DIR)/files/oc-office.config $(1)/etc/config/oc-office
	$(INSTALL_DATA) $(PKG_BUILD_DIR)/files/keep.d $(1)/lib/upgrade/keep.d/openclash-office
endef

Package/$(PKG_NAME)/prerm = $(file <$(CURDIR)/files/prerm)
Package/$(PKG_NAME)/postrm = $(file <$(CURDIR)/files/postrm)

$(eval $(call BuildPackage,$(PKG_NAME)))
