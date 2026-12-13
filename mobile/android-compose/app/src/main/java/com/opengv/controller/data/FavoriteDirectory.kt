package com.opengv.controller.data

/** Bookmarks are local addresses, not a source of presence or account authorization. */
internal fun recentFavorites(devices: List<Device>): List<Device> =
    devices.filter { it.lastUsedAt > 0L }.sortedByDescending { it.lastUsedAt }

/** Clear only the records the user saw. A newer successful visit wins over an old dialog. */
internal fun clearRecentFavorites(devices: List<Device>, shown: List<Device>): List<Device> {
    val visits = shown.associateBy { it.id }
    return devices.map { device ->
        val visit = visits[device.id]
        if (device.lastUsedAt > 0 && visit != null && visit.lastUsedAt == device.lastUsedAt &&
            normalizeAddress(visit.address) == normalizeAddress(device.address)) {
            device.copy(lastUsedAt = 0L)
        } else device
    }
}

internal fun searchFavorites(devices: List<Device>, query: String): List<Device> {
    val text = query.trim()
    if (text.isEmpty()) return devices
    val addressText = normalizeAddress(text)
    return devices.filter { it.name.contains(text, ignoreCase = true) ||
        (addressText.isNotEmpty() && normalizeAddress(it.address).contains(addressText)) }
}

/** A bookmark link carries its ID; a deleted or retargeted link must never select another bookmark. */
internal fun favoriteForConnection(devices: List<Device>, favoriteId: String?, target: String, saveAs: String): Device? {
    val address = normalizeAddress(target)
    if (!isDesktopAddress(address)) return null
    if (favoriteId != null) return devices.firstOrNull {
        it.id == favoriteId && normalizeAddress(it.address) == address
    }
    if (saveAs.isBlank()) return null
    // Reusing an address must not replace the name, note, password or history of its existing bookmark.
    return devices.firstOrNull { normalizeAddress(it.address) == address }
        ?: Device(id = "", name = saveAs.trim(), address = address)
}

/** Repeated explicit saves reuse the identity. Editing never manufactures a presentation time. */
internal fun favoriteForSave(devices: List<Device>, draft: Device, newId: () -> String): Device {
    val address = normalizeAddress(draft.address)
    val old = if (draft.id.isNotEmpty()) devices.firstOrNull { it.id == draft.id }
        else devices.firstOrNull { normalizeAddress(it.address) == address }
    return draft.copy(
        id = old?.id ?: draft.id.ifEmpty(newId),
        note = if (draft.id.isEmpty() && draft.note.isBlank()) old?.note.orEmpty() else draft.note,
        lastUsedAt = if (old != null && normalizeAddress(old.address) == address) old.lastUsedAt else 0L,
    )
}

/** Returns an updated copy only for the same saved LAN endpoint the frame actually came from. */
internal fun presentedFavorites(devices: List<Device>, id: String, target: String, now: Long): List<Device>? {
    if (id.isBlank()) return null
    val selected = favoriteForConnection(devices, id, target, "") ?: return null
    return devices.map { if (it.id == selected.id) it.copy(lastUsedAt = now) else it }
}
