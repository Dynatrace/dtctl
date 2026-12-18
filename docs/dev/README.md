# Developer Documentation

This directory contains technical documentation for dtctl developers and contributors.

## Core Documentation

### [API_DESIGN.md](API_DESIGN.md)
Complete API design specification for dtctl, including:
- **Design Principles** - Philosophy and guidelines (kubectl-inspired, DX-first, AI-native)
- **Command Structure** - Verb-noun patterns, core commands, syntax
- **Resource Types** - All supported Dynatrace resources (dashboards, workflows, SLOs, etc.)
- **Common Operations** - CRUD patterns, filtering, output formats
- **Configuration & Context** - Multi-environment management
- **Advanced Features** - Wait conditions, watch mode, diff, templating

**Use this for**: Understanding the overall design, command patterns, and resource capabilities.

---

### [ARCHITECTURE.md](ARCHITECTURE.md)
Technical architecture and implementation details:
- **Technology Stack** - Go, Cobra, Viper, HTTP client libraries
- **Project Structure** - Directory layout, package organization
- **Development Workflow** - Setup, building, testing, CI/CD
- **Core Patterns** - Command handler pattern, resource handlers, output formatting
- **Dependencies** - Third-party libraries and rationale

**Use this for**: Setting up development environment, understanding code structure, adding new features.

---

### [SECURITY_POSTURE.md](SECURITY_POSTURE.md)
Which launch security controls apply to dtctl, and why:
- **Credentials at rest** - Why owner-only token files are accepted as the fallback to the OS keyring
- **Controls that do not apply** - Penetration test, network policies and DDoS protection, with rationale

**Use this for**: Security and launch reviews, and before changing how credentials are stored.

---

### [IMPLEMENTATION_STATUS.md](IMPLEMENTATION_STATUS.md)
Current implementation status and feature tracking:
- ✅ **Implemented Features** - Verbs, resources, special features
- 📊 **Resource Matrix** - Which operations are supported for each resource
- 🔮 **Future Features** - Link to planned features

**Use this for**: Checking what's already implemented, finding gaps, planning work.

---

### [FUTURE_FEATURES.md](FUTURE_FEATURES.md)
Detailed implementation plan for upcoming features:
- Platform Management
- State Management for Apps
- Grail Filter Segments, Fieldsets, Resource Store

**Use this for**: Understanding upcoming work, implementation priorities, detailed task breakdown.

---

### [ALIAS_DESIGN.md](ALIAS_DESIGN.md)
Command alias system design:
- **User Experience** - Setting, listing, deleting, importing/exporting aliases
- **Parameterization** - Positional parameters ($1, $2) for reusable templates
- **Shell Expansion** - Pipe dtctl output through external tools via `!` prefix
- **Technical Design** - Storage in config, resolution order, builtin safety checks
- **Testing Strategy** - Unit, resolution, and integration test plans

**Use this for**: Understanding the alias feature design, implementation plan, and integration points.

---

### [SERVICE_ENGINE_DESIGN.md](SERVICE_ENGINE_DESIGN.md)
dtctl as an in-process library a service calls once per request:
- **The Seams** - Per-invocation command tree, capabilities, session, environment, files, streams
- **Serialization** - Why invocations hold a package mutex, and what that rules out
- **Surface Reduction** - The independent safety / profile / environment / capability axes
- **Rules for Contributors** - `internal/vfs` for user file paths, capability gates, no `os.Exit`
- **`dtctl serve`** - The reference HTTP server and how to add a protocol

**Use this for**: Changing anything in `internal/cmd/`, adding a command, or reading a user-supplied file.

---

### [GENERIC_API_ACCESS.md](GENERIC_API_ACCESS.md)
API spec discovery and the governed HTTP passthrough:
- **Discovery** - `dtctl get apis`, `dtctl describe api`, and the (undocumented) index/spec conventions
- **The Gate** - why the HTTP method does not decide the safety operation, and what does
- **Never the Integration Target** - advice, not a stability caveat (`exec api` is `stable`): unadvertised commands, native-command suggestions, the coverage map
- **Disclosure Rules** - dtctl mirrors the environment's index and filters nothing

**Use this for**: touching `sdk/api/apispec/`, `internal/resources/api/`, `internal/cmd/exec_api.go`, or the native-coverage map.

---

### [../LIVE_DEBUGGER.md](../LIVE_DEBUGGER.md)
User-facing Live Debugger workflow documentation:
- **Workspace Filters** - Target runtimes with `dtctl update breakpoint --filters`
- **Breakpoint Lifecycle** - Create, get, describe, edit, and delete breakpoint commands
- **Status Inspection** - Use `dtctl describe <id|filename:line>` to inspect rollout and errors
- **Snapshot Viewing** - Use `dtctl query ... --decode-snapshots` for decoded snapshot output

**Use this for**: Understanding the current CLI workflow for Live Debugger features and keeping user-facing docs aligned with implementation.

---

## Quick Reference

**New to dtctl development?** Start here:
1. Read [API_DESIGN.md](API_DESIGN.md) - Design Principles section
2. Review [ARCHITECTURE.md](ARCHITECTURE.md) - Setup your environment
3. Check [IMPLEMENTATION_STATUS.md](IMPLEMENTATION_STATUS.md) - See what's done

**Adding a new resource?** Follow this pattern:
1. Define in [API_DESIGN.md](API_DESIGN.md) - Resource Types section
2. Implement in `internal/resources/<resource>/`
3. Add commands in `internal/cmd/` - read user-supplied file paths through `internal/vfs` (not `os.ReadFile`), gate every subprocess spawn on `cmd.Capabilities`, and return errors instead of calling `os.Exit` (see [SERVICE_ENGINE_DESIGN.md](SERVICE_ENGINE_DESIGN.md))
4. Update [IMPLEMENTATION_STATUS.md](IMPLEMENTATION_STATUS.md)
5. Add tests in `test/`

**Proposing a new feature?**
1. Check [FUTURE_FEATURES.md](FUTURE_FEATURES.md) to avoid duplicates
2. Create detailed design spec
3. Add to future features plan

---

## Documentation Maintenance

- Keep docs in sync with code changes
- Update IMPLEMENTATION_STATUS.md when completing features
- Cross-link related sections
- Include examples and use cases
- Date significant updates
