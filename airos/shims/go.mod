// This go.mod only marks airos/shims as a separate module so that the go
// command doesn't treat the shims as packages of lyrebird itself ("./...").
// The files are compiled as part of the vendored modules they are copied
// into by airos/build.sh, and this file is not copied.
module gitlab.torproject.org/tpo/anti-censorship/pluggable-transports/lyrebird/airos/shims

go 1.26.0
