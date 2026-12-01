package routes

import "net/url"

// GLBDecisionPath returns the escaped path below the GLB endpoint that a
// registered GLB decision route reads, or false when the route or its
// identifiers do not fit.
func GLBDecisionPath(route string, parents []string, resource string) (string, bool) {
	for _, id := range parents {
		if id == "" {
			return "", false
		}
	}
	const base = "v1/global-load-balancers"
	switch {
	case (route == "glb.lb.get" || route == "glb.lb.delete") && len(parents) == 0 && resource != "":
		return base + "/" + url.PathEscape(resource), true
	case route == "glb.pool.list" && len(parents) == 1 && resource == "":
		return base + "/" + url.PathEscape(parents[0]) + "/global-pools", true
	case (route == "glb.pool.get" || route == "glb.pool.delete") && len(parents) == 1 && resource != "":
		return base + "/" + url.PathEscape(parents[0]) + "/global-pools/" + url.PathEscape(resource), true
	case route == "glb.group.list" && len(parents) == 2 && resource == "":
		return base + "/" + url.PathEscape(parents[0]) + "/global-pools/" + url.PathEscape(parents[1]) + "/pool-members", true
	case route == "glb.listener.list" && len(parents) == 1 && resource == "":
		return base + "/" + url.PathEscape(parents[0]) + "/global-listeners", true
	case (route == "glb.listener.get" || route == "glb.listener.delete") && len(parents) == 1 && resource != "":
		return base + "/" + url.PathEscape(parents[0]) + "/global-listeners/" + url.PathEscape(resource), true
	}
	return "", false
}
