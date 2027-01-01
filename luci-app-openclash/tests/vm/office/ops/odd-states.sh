# states that a cut-off install can leave, which the third review found: see ../router/odd-states.sh (TXE-13744)
. "$OFF/router/helpers.sh"
proves handled
prepare() { hot_install "$PACKAGE" && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk; hot_helper "$PACKAGE" /tmp/oc-hot.sh
   vm "cat > /tmp/office-odd.sh" < "$OFF/router/odd-states.sh"
   on_router 200 "sh /tmp/office-odd.sh"
   prove handled evidence
}
