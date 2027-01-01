# opkg writes its list of installed packages in place, and when it is killed just then, with whatever
# package, it can install nothing any more. First such a list, cut at six places: our helper has to make it
# whole from opkg's own files, and install. Then the hot install killed 5 times at that moment (TXE-13744)
. "$OFF/router/helpers.sh"
proves rebuilt put-back
allow_package_files
servfail_known
prepare() { hot_install "$PACKAGE" && next_version "$PACKAGE" /work/next.ipk && note_package 1 /work/note-1.ipk && note_package 2 /work/note-2.ipk; }
op() {
   put_package "$PACKAGE" /tmp/this.ipk; put_package /work/next.ipk /tmp/next.ipk; hot_helper "$PACKAGE" /tmp/oc-hot.sh
   put_package /work/note-1.ipk /tmp/note-1.ipk; put_package /work/note-2.ipk /tmp/note-2.ipk
   vm "cat > /tmp/office-status.sh" < "$OFF/router/status-cut.sh"
   on_router 300 "sh /tmp/office-status.sh rebuilt"
   prove rebuilt evidence
   on_router 300 "sh /tmp/office-status.sh put-back"
   prove put-back evidence
}
