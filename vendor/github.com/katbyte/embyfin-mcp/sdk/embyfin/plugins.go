package embyfin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/katbyte/embyfin-mcp/sdk/emby/4.10.0.40/emby"
	"github.com/katbyte/embyfin-mcp/sdk/jf/12.1.0/jf"
	"github.com/katbyte/go-kt/lock"
	apiclient "github.com/katbyte/pandorest/client"
)

// Package is a plugin the server's catalogue offers to install.
type Package struct {
	Name string
	// ID is what ties a package to the plugin it installs: an installed plugin has the same id
	ID          string
	Category    string
	Description string
	Owner       string
	// Premium is a plugin that works only with Emby Premiere. Jellyfin has none
	Premium bool
	// Versions are what the catalogue offers of it, newest first
	Versions []PackageVersion
}

// PackageVersion is one version of a plugin the catalogue offers.
type PackageVersion struct {
	Version string
	// Class is Emby's word for how finished the version is: Release, Beta or Dev. Jellyfin has none
	Class string
	// Needs is the oldest server the version runs on, as the catalogue says it
	Needs    string
	Released string
	Notes    string
	// Repository and RepositoryURL are the catalogue the version comes from, which Jellyfin alone names: it reads several
	Repository    string
	RepositoryURL string
}

// Newest is the newest version of a package that is finished and runs on the server: on Emby the newest Release the server is new enough for,
// on Jellyfin the newest it lists, which has left out what this server cannot run. nil when there is none.
func (p *Package) Newest(serverVersion string) *PackageVersion {
	for i := range p.Versions {
		v := &p.Versions[i]
		if v.Class != "" && v.Class != string(emby.PackageVersionClassRelease) {
			continue
		}
		if v.Class != "" && v.Needs != "" && CompareVersions(v.Needs, serverVersion) > 0 {
			continue
		}

		return v
	}

	return nil
}

// CompareVersions orders two versions written as numbers between dots, 1.10 after 1.9 and 3.8.11 the same as 3.8.11.0. A part that is no number
// counts as 0.
func CompareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(strings.TrimSpace(as[i]))
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(strings.TrimSpace(bs[i]))
		}
		if x != y {
			return cmp.Compare(x, y)
		}
	}

	return 0
}

// Packages lists the plugins the server's catalogue offers for a server, each with its versions newest first. The server fetches the catalogue
// from outside as it answers. Emby's also lists the server itself, plugins for its other programs and ones withdrawn, which are left out.
func (c *Client) Packages(ctx context.Context) ([]Package, error) {
	var packages []Package
	if c.isEmby() {
		res, err := c.emby.Package.GetPackages(ctx)
		if err != nil {
			return nil, err
		}
		for i := range res.Answer {
			d := &res.Answer[i]
			if d.Type != embyUserInstalled || d.TargetSystem != emby.PackageTargetSystemServer {
				continue
			}

			p := Package{Name: d.Name, ID: d.Guid, Category: d.Category, Description: d.ShortDescription, Owner: d.Owner, Premium: d.IsPremium}
			for j := range d.Versions {
				v := &d.Versions[j]
				p.Versions = append(p.Versions, PackageVersion{Version: v.VersionStr, Class: string(v.Classification), Needs: v.RequiredVersionStr, Released: embyDate(v.Timestamp), Notes: v.Description})
			}
			packages = append(packages, p)
		}
	} else {
		res, err := c.jf.Plugin.GetPackages(ctx)
		if err != nil {
			return nil, err
		}
		for i := range res.Answer {
			d := &res.Answer[i]

			p := Package{Name: d.Name, ID: d.Guid, Category: d.Category, Description: cmp.Or(d.Description, d.Overview), Owner: d.Owner}
			for j := range d.Versions {
				v := &d.Versions[j]
				p.Versions = append(p.Versions, PackageVersion{Version: v.Version, Needs: v.TargetAbi, Released: v.Timestamp, Notes: v.Changelog, Repository: v.RepositoryName, RepositoryURL: v.RepositoryUrl})
			}
			packages = append(packages, p)
		}
	}

	for i := range packages {
		slices.SortStableFunc(packages[i].Versions, func(a, b PackageVersion) int { return CompareVersions(b.Version, a.Version) })
	}
	slices.SortStableFunc(packages, func(a, b Package) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return packages, nil
}

// embyUserInstalled is Emby's type for a package a person installs: the others are the server itself and plugins withdrawn.
const embyUserInstalled = "UserInstalled"

// FindPackage finds a package in the catalogue by name, whatever its case, or by id.
func (c *Client) FindPackage(ctx context.Context, nameOrID string) (*Package, error) {
	packages, err := c.Packages(ctx)
	if err != nil {
		return nil, err
	}
	for i := range packages {
		if strings.EqualFold(packages[i].Name, nameOrID) || SamePlugin(packages[i].ID, nameOrID) {
			return &packages[i], nil
		}
	}

	return nil, fmt.Errorf("the server's catalogue has no plugin named %q: plugin_catalog lists the %d it has", nameOrID, len(packages))
}

// SamePlugin reports whether two plugin ids are the same one: Jellyfin writes an id with its dashes in one place and without in another.
func SamePlugin(a, b string) bool {
	bare := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "-", "")) }

	return a != "" && bare(a) == bare(b)
}

// setAside are Jellyfin's words for a version of a plugin it keeps and does not run: one it moved on from, one that would not load, one taken out.
var setAside = []string{string(jf.PluginStatusSuperseded), string(jf.PluginStatusSuperceded), string(jf.PluginStatusMalfunctioned), string(jf.PluginStatusDeleted), string(jf.PluginStatusNotSupported)}

// CurrentPlugin is the plugin among those listed that match, at the version the server runs or will run from its next start. Jellyfin lists a
// plugin once for each version it keeps: a version it has set aside loses to one it has not, and after that the newer wins. nil when none matches.
func CurrentPlugin(plugins []Plugin, match func(p *Plugin) bool) *Plugin {
	var current *Plugin
	for i := range plugins {
		p := &plugins[i]
		if !match(p) {
			continue
		}

		if current == nil {
			current = p

			continue
		}
		aside, was := slices.Contains(setAside, p.Status), slices.Contains(setAside, current.Status)
		if (was && !aside) || (was == aside && CompareVersions(p.Version, current.Version) > 0) {
			current = p
		}
	}

	return current
}

// FindPlugin finds an installed plugin by name, whatever its case, or by id, at the version the server runs (CurrentPlugin).
func (c *Client) FindPlugin(ctx context.Context, nameOrID string) (*Plugin, error) {
	plugins, err := c.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	if p := CurrentPlugin(plugins, func(p *Plugin) bool { return strings.EqualFold(p.Name, nameOrID) || SamePlugin(p.ID, nameOrID) }); p != nil {
		return p, nil
	}

	names := make([]string, 0, len(plugins))
	for i := range plugins {
		names = append(names, plugins[i].Name)
	}
	slices.Sort(names)

	return nil, fmt.Errorf("no plugin named %q is installed (have: %s)", nameOrID, strings.Join(slices.Compact(names), ", "))
}

// InstallPackage has the server download one version of a plugin and install it, over the version it has when it has one. The server answers
// once it has taken the ask and installs in the background; the plugin runs after the server's next start.
func (c *Client) InstallPackage(ctx context.Context, p *Package, v *PackageVersion) error {
	var err error
	if c.isEmby() {
		_, err = c.emby.Package.PostPackagesInstalledByName(ctx, p.Name, emby.PostPackagesInstalledByNameOptions{AssemblyGuid: p.ID, Version: v.Version, UpdateClass: emby.PackageVersionClass(v.Class)})
	} else {
		_, err = c.jf.Plugin.InstallPackage(ctx, p.Name, jf.InstallPackageOptions{AssemblyGuid: p.ID, Version: v.Version, RepositoryUrl: v.RepositoryURL})
	}

	return err
}

// UninstallPlugin takes an installed plugin out of the server: Emby by its id, Jellyfin every version it keeps of it, or one it had set aside
// would be what it runs next. It goes at the server's next start.
func (c *Client) UninstallPlugin(ctx context.Context, p *Plugin) error {
	if c.isEmby() {
		_, err := c.emby.Plugin.DeletePluginsById(ctx, p.ID)

		return err
	}

	plugins, err := c.Plugins(ctx)
	if err != nil {
		return err
	}
	for i := range plugins {
		if !SamePlugin(plugins[i].ID, p.ID) {
			continue
		}
		if _, err := c.jf.Plugin.UninstallPluginByVersion(ctx, plugins[i].ID, plugins[i].Version); err != nil {
			return fmt.Errorf("version %s: %w", plugins[i].Version, err)
		}
	}

	return nil
}

// UninstallNewerPluginVersions takes out every version Jellyfin keeps of a plugin that is newer than the one given, and answers with them.
// Jellyfin keeps the version a plugin was moved down from, and lists it as broken from its next start. Emby keeps one version, so nothing goes.
func (c *Client) UninstallNewerPluginVersions(ctx context.Context, id, version string) ([]string, error) {
	if c.isEmby() {
		return nil, nil
	}

	plugins, err := c.Plugins(ctx)
	if err != nil {
		return nil, err
	}

	var gone []string
	for i := range plugins {
		if !SamePlugin(plugins[i].ID, id) || CompareVersions(plugins[i].Version, version) <= 0 {
			continue
		}
		if _, err := c.jf.Plugin.UninstallPluginByVersion(ctx, plugins[i].ID, plugins[i].Version); err != nil {
			return gone, fmt.Errorf("version %s: %w", plugins[i].Version, err)
		}
		gone = append(gone, plugins[i].Version)
	}

	return gone, nil
}

// ErrNoPluginSwitch is what SetPluginEnabled answers on Emby, which has no way to switch a plugin off short of taking it out.
var ErrNoPluginSwitch = errors.New("a plugin is switched off and on only on Jellyfin: on Emby it is installed or it is not")

// SetPluginEnabled switches a Jellyfin plugin on or off, which takes hold at the server's next start.
func (c *Client) SetPluginEnabled(ctx context.Context, p *Plugin, on bool) error {
	if c.isEmby() {
		return ErrNoPluginSwitch
	}

	var err error
	if on {
		_, err = c.jf.Plugin.EnablePlugin(ctx, p.ID, p.Version)
	} else {
		_, err = c.jf.Plugin.DisablePlugin(ctx, p.ID, p.Version)
	}

	return err
}

// ErrNoPluginSettings is a plugin that keeps no settings where the server hands them out: it has none, or keeps them its own way.
var ErrNoPluginSettings = errors.New("the plugin keeps no settings the server hands out")

// pluginConfigPath is where both servers keep a plugin's settings document.
func pluginConfigPath(p *Plugin) string {
	return "/Plugins/" + url.PathEscape(p.ID) + "/Configuration"
}

// PluginConfig reads a plugin's settings as one document, every setting by the plugin's own name and as the server sent it. The values are not
// blanked: a plugin keeps its passwords and keys here.
func (c *Client) PluginConfig(ctx context.Context, p *Plugin) (map[string]any, error) {
	if !p.HasSettings {
		return nil, fmt.Errorf("%s: %w", p.Name, ErrNoPluginSettings)
	}

	var doc map[string]any
	if err := c.document(ctx, pluginConfigPath(p), p.Name+"'s settings", &doc); err != nil {
		return nil, err
	}

	return doc, nil
}

// EditPluginConfig changes a plugin's settings: the document is read whole, handed to change, and sent back whole, as neither server takes one
// setting. It answers with the document as it was and as the server gives it afterwards. A change that returns ErrConfigUnchanged sends nothing.
// Changes from this process take turns, or the later would undo the earlier.
func (c *Client) EditPluginConfig(ctx context.Context, p *Plugin, change func(doc map[string]any) error) (before, after map[string]any, err error) {
	unlock := lock.ByString(c.baseURL + " plugin settings " + p.ID)
	defer unlock()

	if before, err = c.PluginConfig(ctx, p); err != nil {
		return nil, nil, err
	}
	// a second copy to change, so that before stays as it was read
	doc, err := c.PluginConfig(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if err := change(doc); err != nil {
		if errors.Is(err, ErrConfigUnchanged) {
			return before, before, nil
		}

		return nil, nil, err
	}

	req, err := c.base().NewRequest(ctx, apiclient.RequestOptions{
		ContentType:         "application/json",
		ExpectedStatusCodes: []int{http.StatusNoContent, http.StatusOK},
		HTTPMethod:          http.MethodPost,
		Path:                pluginConfigPath(p),
	})
	if err != nil {
		return nil, nil, err
	}
	if err := req.Marshal(doc); err != nil {
		return nil, nil, err
	}
	if _, err := req.Execute(ctx); err != nil {
		return nil, nil, err
	}
	if after, err = c.PluginConfig(ctx, p); err != nil {
		return before, nil, fmt.Errorf("the server took the change, and %s's settings could not be read again to check it: %w", p.Name, err)
	}

	return before, after, nil
}

// Restart asks the server to stop and start again. It answers once the server has taken the ask: the server then goes away for a while, and
// every stream and task it was running ends.
func (c *Client) Restart(ctx context.Context) error {
	var err error
	if c.isEmby() {
		_, err = c.emby.System.PostSystemRestart(ctx)
	} else {
		_, err = c.jf.System.RestartApplication(ctx)
	}

	return err
}
