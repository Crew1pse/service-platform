package main

func canTransition(a account, client, executor *int64, old, next string) bool {
	if a.Role == "admin" {
		return (old == "offered" && next == "created") || (old == "created" && next == "offered") || (next == "cancelled" && (old == "created" || old == "offered" || old == "accepted"))
	}
	if a.Role == "client" && client != nil && *client == a.ID {
		return (old == "awaiting_confirmation" && next == "completed") || (next == "cancelled" && (old == "created" || old == "offered"))
	}
	if a.Role == "executor" && executor != nil && *executor == a.ID {
		if old == "offered" && next == "created" {
			return true
		}
		return map[string]string{"offered": "accepted", "accepted": "on_the_way", "on_the_way": "arrived", "arrived": "in_progress", "in_progress": "awaiting_confirmation"}[old] == next && next != ""
	}
	return false
}
func recordAccess(role, section, method string) bool {
	if role == "admin" {
		return true
	}
	if section == "services" {
		return method == "GET"
	}
	if section == "support" || section == "disputes" {
		return true
	}
	return role == "executor" && (section == "schedule" || section == "teams" || section == "payouts")
}
