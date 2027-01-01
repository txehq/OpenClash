# stock OpenClash removed with opkg: what a removal does without us. Fails like remove-package
# Clash's clients lose its DNS for good, so this always fails (../first-run.md)
proves removed
allow_openclash_gone
op() { package_remove; }
