import { execFileSync, spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { homedir } from 'node:os';

const binary = process.argv[2] ?? 'app';
const settings = execFileSync('go', ['version', '-m', binary], { encoding: 'utf8' });
if (!settings.includes('-trimpath=true') || settings.includes('\tvcs=')) {
    throw new Error('Expected a path-trimmed binary without VCS metadata');
}

const symbols = spawnSync('go', ['tool', 'nm', binary], { encoding: 'utf8' });
// Stripped Mach-O files retain imports. Stripped ELF files have no symbol section.
if (symbols.status === 0 ? /\bmain\.main$/m.test(symbols.stdout) : !symbols.stderr?.includes('no symbols')) {
    throw new Error('Could not verify that the application binary is stripped');
}

const bytes = readFileSync(binary);
const paths = [process.cwd(), homedir(), '/Users/', '/home/', 'C:\\Users\\'];
if (paths.some((path) => path.length > 1 && bytes.includes(path))) {
    throw new Error('Application binary contains a local path');
}
