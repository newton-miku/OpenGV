import com.opengv.controller.data.Device;
import com.opengv.controller.data.FavoriteDirectoryKt;
import java.util.List;

/** Runs against the production pure Kotlin policy with no Android, account, network or native input. */
class FavoriteDirectoryCheck {
    static void check(boolean ok, String label) {
        if (!ok) throw new AssertionError(label);
    }

    public static void main(String[] args) {
        Device office = new Device("office", "Office PC", "192.168.1.24:47000", "desk", 23L);
        Device house = new Device("house", "家中电脑", "10.0.0.17", "", 0L);
        List<Device> all = List.of(office, house);
        check(FavoriteDirectoryKt.searchFavorites(all, " ").equals(all), "blank search preserves order");
        check(FavoriteDirectoryKt.searchFavorites(all, "OFFice").equals(List.of(office)), "name search");
        check(FavoriteDirectoryKt.searchFavorites(all, "192。168.1").equals(List.of(office)), "address search");
        check(FavoriteDirectoryKt.searchFavorites(all, "not here").isEmpty(), "no synthetic search hit");
        check(FavoriteDirectoryKt.favoriteForConnection(all, "office", office.getAddress(), "") == office,
            "saved entry keeps identity even without opting to replace its code");
        check(FavoriteDirectoryKt.favoriteForConnection(all, null, office.getAddress(), "rename?") == office,
            "explicit save reuses the bookmark and does not overwrite its metadata");
        check(FavoriteDirectoryKt.favoriteForConnection(all, null, office.getAddress(), "") == null,
            "manual unremembered connection is not associated by inference");
        check(FavoriteDirectoryKt.favoriteForConnection(all, "deleted", office.getAddress(), "new") == null,
            "a stale ID cannot turn into a new bookmark");
        check(FavoriteDirectoryKt.favoriteForConnection(all, "office", house.getAddress(), "new") == null,
            "cannot bind the address of another desktop to the saved identity");
        check(FavoriteDirectoryKt.favoriteForConnection(all, null, "123456789", "host") == null,
            "account ID cannot use the LAN path");
        Device fresh = FavoriteDirectoryKt.favoriteForConnection(all, null, " 10。0。0。9 ", " Lab ");
        check(fresh != null && fresh.getId().isEmpty() && fresh.getName().equals("Lab") &&
            fresh.getAddress().equals("10.0.0.9") && fresh.getLastUsedAt() == 0L, "new save is not a connection");
        check(FavoriteDirectoryKt.presentedFavorites(all, "", house.getAddress(), 41L) == null, "no bookmark");
        check(FavoriteDirectoryKt.presentedFavorites(all, "office", house.getAddress(), 41L) == null, "address changed");
        check(FavoriteDirectoryKt.presentedFavorites(List.of(house), "office", office.getAddress(), 41L) == null, "deleted");
        List<Device> updated = FavoriteDirectoryKt.presentedFavorites(all, "office", "192。168.1.24：47000", 41L);
        check(updated != null && updated.get(0).getLastUsedAt() == 41L && updated.get(1) == house &&
            office.getLastUsedAt() == 23L && updated.get(0).getNote().equals("desk"), "presented updates just the selected timestamp");
        List<Device> recent = FavoriteDirectoryKt.recentFavorites(all);
        check(recent.equals(List.of(office)), "only real previously presented favorites appear in recent connections");
        List<Device> cleared = FavoriteDirectoryKt.clearRecentFavorites(all, recent);
        check(cleared.get(0).getLastUsedAt() == 0L && cleared.get(0).getAddress().equals(office.getAddress()) &&
            cleared.get(0).getName().equals(office.getName()) && cleared.get(1) == house,
            "clear history preserves device bookmarks and their non-history metadata");
        Device newerVisit = new Device("office", office.getName(), office.getAddress(), office.getNote(), 24L);
        check(FavoriteDirectoryKt.clearRecentFavorites(List.of(newerVisit, house), recent).get(0).getLastUsedAt() == 24L,
            "a connection newer than the displayed edit snapshot is never erased");
        List<Device> changedEndpoint = List.of(new Device("office", office.getName(), "10.0.0.8", office.getNote(), 23L), house);
        check(FavoriteDirectoryKt.clearRecentFavorites(changedEndpoint, recent).get(0).getLastUsedAt() == 23L,
            "a stale history edit cannot clear a retargeted bookmark");
        Device edited = FavoriteDirectoryKt.favoriteForSave(all, new Device("office", "New label", office.getAddress(), "new note", 0L), () -> "never");
        check(edited.getId().equals("office") && edited.getLastUsedAt() == 23L && edited.getName().equals("New label"),
            "editing preserves the latest stored history");
        Device formatted = FavoriteDirectoryKt.favoriteForSave(all,
            new Device("office", "Renamed", " 192。168.1.24：47000 ", "desk", 0L), () -> "never");
        check(formatted.getLastUsedAt() == 23L, "normalized spelling names the same endpoint");
        for (String target : List.of("192.168.1.25:47000", "192.168.1.24:47001")) {
            Device moved = FavoriteDirectoryKt.favoriteForSave(all,
                new Device("office", office.getName(), target, office.getNote(), 23L), () -> "never");
            check(moved.getId().equals(office.getId()) && moved.getLastUsedAt() == 0L,
                "retargeting a bookmark cannot inherit presentation history: " + target);
            List<Device> afterEdit = List.of(moved, house);
            check(FavoriteDirectoryKt.presentedFavorites(afterEdit, "office", office.getAddress(), 52L) == null,
                "a late frame from the old endpoint cannot recreate history");
            List<Device> presented = FavoriteDirectoryKt.presentedFavorites(afterEdit, "office", target, 53L);
            check(presented != null && presented.get(0).getLastUsedAt() == 53L && presented.get(1) == house,
                "first presentation on the new endpoint starts its own history");
        }
        Device duplicate = FavoriteDirectoryKt.favoriteForSave(all, new Device("", "New label", office.getAddress(), "", 0L), () -> "never");
        check(duplicate.getId().equals("office") && duplicate.getNote().equals("desk") && duplicate.getLastUsedAt() == 23L, "repeat add is not a duplicate");
        Device added = FavoriteDirectoryKt.favoriteForSave(all, new Device("", "lab", "10.0.0.1", "", 99L), () -> "allocated");
        check(added.getId().equals("allocated") && added.getLastUsedAt() == 0L, "new metadata is not proof of a rendered session");
        System.out.println("FavoriteDirectoryCheck: OK");
    }
}
