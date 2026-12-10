SUMMARY = "JetKVM Cloud compatibility extension for OneKVM"
DESCRIPTION = "Connects OneKVM to JetKVM Cloud-compatible signaling, WebRTC video, and HID."
HOMEPAGE = "https://github.com/onekvm/onekvm-extension-jetkvm-cloud"
LICENSE = "GPL-2.0-only"
LIC_FILES_CHKSUM = "file://src/${GO_IMPORT}/LICENSE;md5=ee88fdcfc60336e910039c32fc8c58eb"
PV = "0.1.0"
PR = "r3"

GO_IMPORT = "github.com/onekvm/onekvm-extension-jetkvm-cloud"
GO_INSTALL = "${GO_IMPORT}/cmd/onekvm-extension-jetkvm-cloud"
ONEKVM_EXTENSION_SOURCE ?= "${S}/src/${GO_IMPORT}"
ONEKVM_EXTENSION_SOURCE_REV ?= "${ONEKVM_COMPONENT_SRCREV}"
do_compile[vardeps] += "ONEKVM_EXTENSION_SOURCE_REV"

ONEKVM_COMPONENT_GIT_URI ??= "git://github.com/onekvm/onekvm-extension-jetkvm-cloud.git;protocol=https;branch=main"
ONEKVM_COMPONENT_SRCREV ??= ""
SRC_URI = "${ONEKVM_COMPONENT_GIT_URI};destsuffix=${GO_SRCURI_DESTSUFFIX}"
SRCREV = "${ONEKVM_COMPONENT_SRCREV}"

include onekvm-extension-cloud-jetkvm-go-mods.inc
include onekvm-extension-cloud-jetkvm-licenses.inc

inherit go-mod go-mod-update-modules onekvm-extension

python __anonymous() {
    references = (d.getVar("LIC_FILES_CHKSUM") or "").split()
    cache = d.getVar("GOMODCACHE")
    d.setVar("LIC_FILES_CHKSUM", " ".join(
        reference.replace("file://pkg/mod/", "file://" + cache + "/", 1)
        for reference in references))
}

CGO_ENABLED = "0"
GOBUILDFLAGS:remove = "-buildmode=pie"
GO_LINKSHARED = ""
GOWORK = "off"
GOTOOLCHAIN = "local"
GOMODCACHE = "${UNPACKDIR}/go/pkg/mod"
GO_UPDATE_SOURCE = "${UNPACKDIR}/${@os.path.join(os.path.basename(d.getVar('S')), 'src', d.getVar('GO_IMPORT'))}"
GO_EXTRA_LDFLAGS:append = " -X main.version=${PV}"
export GOWORK
export GOTOOLCHAIN

ONEKVM_EXTENSION_ID = "cloud-jetkvm"
ONEKVM_EXTENSION_API_VERSION = "2"
ONEKVM_EXTENSION_MANIFEST_TEMPLATE = "${ONEKVM_EXTENSION_SOURCE}/manifest.json.in"
RDEPENDS:${PN} += "onekvm-core (>= 0.1.0-r1) onekvm-extension-dedicated-account onekvm-extension-dedicated-ipc"

do_configure() {
    update_source=${GO_UPDATE_SOURCE}
    if [ ! -d "$update_source" ]; then
        install -d "$(dirname "$update_source")"
        ln -snf ${S} "$update_source"
    fi
}

do_compile() {
    install -d ${B}/bin
    cd "${ONEKVM_EXTENSION_SOURCE}"
    ${GO} build ${GOBUILDFLAGS} -o ${B}/bin/onekvm-extension-jetkvm-cloud ./cmd/onekvm-extension-jetkvm-cloud
}
do_compile[dirs] = "${B}"

do_install() {
    oe_runmake -C "${ONEKVM_EXTENSION_SOURCE}" install \
        BINARY=${B}/bin/onekvm-extension-jetkvm-cloud \
        DESTDIR=${D} PREFIX=${ONEKVM_EXTENSION_ROOT} \
        VERSION=${PV} ARCH=${TARGET_ARCH}
}
