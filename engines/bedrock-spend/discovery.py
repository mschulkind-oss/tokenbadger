"""Bounded history discovery; no Git commands, config files or credentials."""
from dataclasses import dataclass, field
import os
from pathlib import Path

PRUNE = {'.git', '.yolo', 'node_modules', '__pycache__', '.cache', '.forks', '.pnpm-store', '.venv'}
HISTORIES = {'claude': '.claude/projects', 'pi': '.pi/agent/sessions'}

@dataclass
class Source:
    path: str
    agent: str
    workspace: str | None = None
    aliases: list[str] = field(default_factory=list)

@dataclass
class Discovery:
    sources: list[Source]
    repositories: list[str]
    warnings: list[dict]
    path_maps: dict[str, str] = field(default_factory=dict)


def warning(code, path, **extra):
    return dict(code=code, path=str(path), **extra)


def contained(path, approved):
    """Canonical containment, including aliases only to other approved roots."""
    resolved = Path(path).resolve()
    return any(resolved == root or root in resolved.parents for root in approved)


def walk(root, prune, warnings, approved):
    """Follow directory aliases only inside the explicitly approved boundaries."""
    root = Path(root).expanduser()
    if not contained(root, approved):
        warnings.append(warning('symlink-outside-root', root))
        return
    if not root.is_dir():
        warnings.append(warning('missing-root', root))
        return
    seen = set()
    def error(exc):
        warnings.append(warning('unreadable-directory', exc.filename or root))
    for base, dirs, files in os.walk(root, followlinks=True, onerror=error):
        try:
            st = os.stat(base)
        except OSError:
            warnings.append(warning('unreadable-directory', base)); dirs[:] = []; continue
        key = (st.st_dev, st.st_ino)
        if key in seen:
            dirs[:] = []; continue
        seen.add(key)
        safe_dirs = []
        for name in sorted(d for d in dirs if d not in prune):
            child = Path(base)/name
            if contained(child, approved): safe_dirs.append(name)
            else: warnings.append(warning('symlink-outside-root', child))
        dirs[:] = safe_dirs
        yield Path(base), files


def discover(roots=(), *, native_roots=None, home=None, path_maps=None):
    """roots: repository search directories; native_roots: agent -> history roots.

    None uses ONLY ~/.claude/projects and ~/.pi/agent/sessions; {} disables them.
    Source.workspace wins over native aliases for jail /workspace attribution.
    """
    warnings, repos = [], set()
    roots = [Path(root).expanduser() for root in roots]
    repo_boundaries = [root.resolve() for root in roots]
    for root in roots:
        for base, _ in walk(root, PRUNE, warnings, repo_boundaries):
            git = base/'.git'
            if git.is_dir() or git.is_file():
                repos.add(str(base.resolve()))
    candidates = []
    if native_roots is None:
        home = Path(home or Path.home())
        native_roots = {agent: [home/path] for agent, path in HISTORIES.items()}
    for agent, paths in native_roots.items():
        if agent not in HISTORIES:
            raise ValueError('Unsupported history agent: '+agent)
        for root in paths:
            candidates.append((agent, Path(root).expanduser(), None))
    # Explicit native roots authorize canonical targets, even if the root is an
    # alias. Derived YOLO roots may not authorize external paths on their own.
    approved = [root.resolve() for _, root, _ in candidates]
    for repo in sorted(repos):
        for agent, path in HISTORIES.items():
            root = Path(repo)/'.yolo/home'/path.lstrip('.')
            # A repo without YOLO is normal; an explicitly configured missing native root is not.
            if root.exists():
                if not contained(root, [Path(repo), *approved]):
                    warnings.append(warning('symlink-outside-root', root))
                    continue
                candidates.append((agent, root, repo))
    approved.extend(root.resolve() for _, root, _ in candidates)
    physical = {}
    for agent, root, workspace in candidates:
        for base, files in walk(root, {'.git','node_modules','__pycache__'}, warnings, approved):
            for name in sorted(files):
                if not name.endswith('.jsonl'): continue
                path = base/name
                if not path.exists():
                    warnings.append(warning('unreadable-source', path)); continue
                if not contained(path, approved):
                    warnings.append(warning('symlink-outside-root', path)); continue
                try:
                    st = path.stat()
                    if not path.is_file(): continue
                except OSError:
                    warnings.append(warning('unreadable-source', path)); continue
                key = (st.st_dev, st.st_ino)
                alias = str(path.absolute())
                if key in physical:
                    src = physical[key]
                    src.aliases.append(alias)
                    if src.agent != agent: warnings.append(warning('agent-alias-conflict',path))
                    if workspace and not src.workspace:
                        src.path = str(path.resolve()); src.workspace = workspace
                    elif workspace and src.workspace and workspace != src.workspace:
                        warnings.append(warning('workspace-alias-conflict', path))
                else:
                    physical[key] = Source(str(path.resolve()), agent, workspace, [alias])
    if not physical: warnings.append(warning('no-history-sources', '(discovery)'))
    return Discovery(sorted(physical.values(), key=lambda s:s.path), sorted(repos), warnings,
                     dict(path_maps or {}))


def project_for(cwd, workspace, repositories, path_maps=None):
    """Canonical project/path, mapped cwd; absent child cwd inherits workspace."""
    mapped = cwd
    if workspace and (not cwd or cwd == '/workspace' or cwd.startswith('/workspace/')):
        mapped = workspace + (cwd[len('/workspace'):] if cwd else '')
    explicit_project = None
    for old, new in sorted((path_maps or {}).items(), key=lambda x:-len(x[0])):
        if mapped and (mapped == old or mapped.startswith(old.rstrip('/')+'/')):
            trimmed_old = old.rstrip('/')
            mapped = new.rstrip('/') + mapped[len(trimmed_old):]
            explicit_project = str(Path(new).expanduser().resolve())
            break
    if not mapped: return None, None
    mapped = str(Path(mapped).expanduser().resolve())
    matches = [r for r in repositories if mapped == r or mapped.startswith(r.rstrip('/')+'/')]
    # A workflow may change cwd to its agent-state or /tmp scratch directory.
    # That is not a new project: keep known source-workspace attribution while
    # preserving the actual cwd. A different discovered repo still wins.
    return max(matches, key=len) if matches else (explicit_project or workspace or mapped), mapped
