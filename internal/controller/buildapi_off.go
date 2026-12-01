//go:build !faultinject

package controller

// hostBuildAPI: production builds don't register the host-build routes
// before stage 5b-8 (design addendum §13.1 "Enablement", §20).
const hostBuildAPI = false
