#ifndef HTMLFileAppLoaderCore_h
#define HTMLFileAppLoaderCore_h

#include <stddef.h>
#include <stdint.h>

/// The entry version this loader passes to HTMLFileAppMain. Hyperclay Desktop writes
/// the same number into app.json and the install record (htmlfileapps.LoaderVersion).
#define HFA_LOADER_VERSION 1
#define HFA_LIBRARY_IDENTIFIER "com.htmlclay.framework.app-host"
#define HFA_LIBRARY_IN_HOST "Contents/Frameworks/libHTMLFileAppHost.dylib"
/// The team whose window library this loader accepts. It is compiled in, never
/// read from app.json, so nothing written into a bundle after Hyperclay Desktop signed
/// it can make the loader accept another team's library. A build signed by
/// another team changes this line.
#define HFA_TEAM_ID "JC7YGGXYKH"

/// Why the loader stopped. Each is also the loader's exit status.
enum {
    HFAReady = 0,
    HFABundleRefused = 11,
    HFALibraryRefused = 12,
    HFALibraryUnopened = 13,
    HFAEntryMissing = 14,
    HFAAppJSONUnreadable = 20,
    HFAHostMissing = 21,
};

/// Checks the app bundle's own signature, sealed resources included, so an
/// app.json or Info.plist changed after Hyperclay Desktop signed the bundle is refused.
int32_t HFACheckBundle(const char *bundlePath);

/// Reads hostBundleId and teamId from app.json. Both must be present, and the
/// team must be ten capital letters or digits.
int32_t HFAReadAppJSON(const char *path, char *hostID, size_t hostIDSize, char *teamID, size_t teamIDSize);

/// Whether teamID has the shape of an Apple team ID, so it can never change
/// the meaning of the signature requirement it is written into.
int HFATeamIDValid(const char *teamID);

/// The order the loader tries the copies of Hyperclay Desktop Launch Services knows:
/// /Applications, then home's Applications folder, then the rest as listed,
/// never one in a Trash. Writes indexes into order (room for count) and
/// returns how many.
long HFAOrderHosts(const char *const *paths, long count, const char *home, long *order);

/// Finds the copy of Hyperclay Desktop the loader tries first, by its bundle ID.
int32_t HFAFindHost(const char *hostID, char *hostPath, size_t hostPathSize);

/// The first of hostPaths whose window library passes HFACheckLibrary for
/// HFA_TEAM_ID, so an older or broken copy never hides a good one. On
/// HFAReady, libraryPath names it.
int32_t HFAFirstLibrary(const char *const *hostPaths, long count, char *libraryPath, size_t libraryPathSize);

/// Checks the window library is our team's, with our identifier, unchanged.
int32_t HFACheckLibrary(const char *libraryPath, const char *teamID);

/// Everything before loading: the bundle, app.json, Hyperclay Desktop, the library,
/// which must be HFA_TEAM_ID's whatever app.json says. On HFAReady,
/// libraryPath names the library to load.
int32_t HFAFindLibrary(const char *bundlePath, const char *appJSONPath, char *libraryPath, size_t libraryPathSize);

#endif
