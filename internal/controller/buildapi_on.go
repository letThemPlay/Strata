//go:build faultinject

package controller

// hostBuildAPI: test builds (the `faultinject` tag) register the host-build
// routes so that unit and VM tests exercise the real handlers (5b-7).
const hostBuildAPI = true
