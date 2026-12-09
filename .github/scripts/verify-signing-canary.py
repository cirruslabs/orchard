"""Compare the published binary with the same code signed using the full chain."""
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import struct
import subprocess
import tarfile

root = Path('canary').resolve()
reports = Path('signing-report').resolve()
reports.mkdir(exist_ok=True)
env = dict(os.environ, SHELL='/bin/bash', HOMEBREW_NO_AUTO_UPDATE='1',
           HOMEBREW_NO_INSTALL_CLEANUP='1', HOMEBREW_NO_ANALYTICS='1',
           GIT_AUTHOR_NAME='Orchard signing verification',
           GIT_AUTHOR_EMAIL='signing-check@example.invalid',
           GIT_COMMITTER_NAME='Orchard signing verification',
           GIT_COMMITTER_EMAIL='signing-check@example.invalid')
results = {'system': platform.platform(), 'checks': {}}

def command(name, args, *, required=False, timeout=180):
    try:
        p = subprocess.run([str(a) for a in args], capture_output=True, env=env, timeout=timeout)
        result = {'exit_code': p.returncode, 'stdout_bytes': len(p.stdout), 'stderr_bytes': len(p.stderr)}
        (reports / (name + '.stdout')).write_bytes(p.stdout)
        (reports / (name + '.stderr')).write_bytes(p.stderr)
    except subprocess.TimeoutExpired:
        result = {'timeout_seconds': timeout, 'exit_code': None}
    results['checks'][name] = result
    print(name, json.dumps(result), flush=True)
    (reports / 'results.json').write_text(json.dumps(results, indent=2))
    if required and result['exit_code'] != 0:
        raise RuntimeError(name + ' failed; see the uploaded report')
    return result

def sections(binary):
    data = binary.read_bytes()
    assert data[:4] == b'\xcf\xfa\xed\xfe', 'Expected a thin little-endian 64-bit Mach-O'
    count = struct.unpack_from('<I', data, 16)[0]
    offset = 32
    found = {}
    for _ in range(count):
        cmd, size = struct.unpack_from('<II', data, offset)
        assert size >= 8
        if cmd == 0x19:
            nsects = struct.unpack_from('<I', data, offset + 64)[0]
            for i in range(nsects):
                start = offset + 72 + 80 * i
                sect = data[start:start + 16].split(b'\0')[0].decode()
                seg = data[start + 16:start + 32].split(b'\0')[0].decode()
                length = struct.unpack_from('<Q', data, start + 40)[0]
                pos = struct.unpack_from('<I', data, start + 48)[0]
                flags = struct.unpack_from('<I', data, start + 64)[0] & 0xff
                if flags in (1, 12, 18):
                    continue  # Sections with no bytes on disk.
                assert pos + length <= len(data)
                found[seg + '.' + sect] = hashlib.sha256(data[pos:pos + length]).hexdigest()
        offset += size
    assert '__TEXT.__text' in found
    return found

assert platform.machine() == 'arm64', 'Run the ARM64 canary on an ARM64 Mac'
baseline = root / 'baseline'
baseline.chmod(0o755)
assert hashlib.sha256(baseline.read_bytes()).hexdigest() == '8875ad3b34959ca1585860cbbdee447f069846d3aa05ec6d92038640a3b9800e'
candidate = root / 'candidate'
with tarfile.open(root / 'candidate.tar.gz') as archive:
    entries = [entry for entry in archive.getmembers() if entry.isfile() and Path(entry.name).name == 'orchard']
    assert len(entries) == 1
    candidate.write_bytes(archive.extractfile(entries[0]).read())
candidate.chmod(0o755)
assert sections(baseline) == sections(candidate), 'Application code/data changed during signing'
results['identical_application_sections'] = sections(candidate)

for label, binary in [('baseline', baseline), ('candidate', candidate)]:
    command(label + '-requirement', ['codesign', '-d', '-r-', binary], required=True)
    command(label + '-signature', ['codesign', '--verify', '--deep', '--strict', '--verbose=2', binary], required=label == 'candidate')
    command(label + '-version', [binary, '--version'], required=label == 'candidate')
    command(label + '-completion', [binary, 'completion', 'bash'], required=label == 'candidate')

old_requirement = (reports / 'baseline-requirement.stdout').read_text() + (reports / 'baseline-requirement.stderr').read_text()
new_requirement = (reports / 'candidate-requirement.stdout').read_text() + (reports / 'candidate-requirement.stderr').read_text()
assert 'certificate root[field.1.2.840.113635.100.6.2.6]' in old_requirement
assert 'certificate 1[field.1.2.840.113635.100.6.2.6]' in new_requirement
assert results['checks']['baseline-signature']['exit_code'] != 0
assert results['checks']['candidate-completion']['stdout_bytes'] > 0
command('candidate-identity', ['codesign', '--verify', '--strict', '--verbose=2',
        '-R=identifier orchard and anchor apple generic and certificate leaf[subject.OU] = "9M2P8L4D89"', candidate], required=True)
command('candidate-notarization', ['codesign', '--verify', '--strict', '--check-notarization', '--verbose=2', candidate], required=True)

# Local, keg-only formulas exercise the same completion-generation install step
# as openai/tools/orchard, without changing the shared Homebrew tap.
tap = 'local/orchard-signing-check'
command('brew-tap', ['brew', 'tap-new', tap], required=True)
tap_dir = Path(subprocess.check_output(['brew', '--repository', tap], env=env, text=True).strip())
for label, binary, class_name in [('baseline', baseline, 'OrchardBaseline'), ('candidate', candidate, 'OrchardCandidate')]:
    archive_path = root / (label + '-brew.tar.gz')
    with tarfile.open(archive_path, 'w:gz') as archive:
        archive.add(binary, arcname='orchard')
    digest = hashlib.sha256(archive_path.read_bytes()).hexdigest()
    formula = tap_dir / 'Formula' / ('orchard-' + label + '.rb')
    formula.parent.mkdir(exist_ok=True)
    formula.write_text(f'''class {class_name} < Formula
  desc "Temporary Orchard signing verification"
  homepage "https://github.com/openai/orchard"
  url {json.dumps(archive_path.as_uri())}
  version "0.58.0"
  sha256 "{digest}"
  keg_only "Temporary signing verification fixture"

  def install
    bin.install "orchard"
    generate_completions_from_executable(bin/"orchard", "completion")
  end
end
''')
    command(label + '-brew-install', ['brew', 'install', '--formula', tap + '/orchard-' + label],
            required=label == 'candidate', timeout=300)

results['sigkill_reproduced'] = any(results['checks'][name]['exit_code'] in (-9, 137)
    for name in ('baseline-version', 'baseline-completion'))
results['baseline_brew_failed'] = results['checks']['baseline-brew-install']['exit_code'] != 0
(reports / 'results.json').write_text(json.dumps(results, indent=2))
print(json.dumps(results, indent=2))
