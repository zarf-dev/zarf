// SPDX-License-Identifier: Apache-2.0

// Usage from the repository root (requires Node.js and GitHub CLI):
//   node .github/scripts/dry-run-contribution-rules.cjs PR_NUMBER
// Reads live PR data from zarf-dev/zarf; never creates/changes labels or comments.
// No write mode exists. Output describes proposed label changes and violations.
// Exit codes: 0 compliant/exempt/closed PR skipped, 2 violation, 1 verification error.
//
// Uses CONTRIBUTION_PROJECT_TOKEN if set, otherwise gh's normal authentication
// (GH_TOKEN or stored login). Read access to the project and issue repositories
// is required; write access is unnecessary. To add project read scope to a stored
// gh login: gh auth refresh --hostname github.com --scopes read:project
// A fine-grained PAT needs organization Projects: read, and its owner must
// have project access. Public repositories are already readable. Do not paste tokens here.
// CONTRIBUTION_PROJECT_NUMBER overrides the default board number 1.

const { spawnSync } = require('node:child_process');
const check = require('./check-contribution-rules.cjs');

// Only GET endpoints and the checker's GraphQL queries are exposed. There is
// deliberately no local option to enable writes.
function api(args, input) {
  const result = spawnSync('gh', ['api', '--hostname', 'github.com', ...args], {
    input: input && JSON.stringify(input), encoding: 'utf8', maxBuffer: 10 * 1024 * 1024,
    env: { ...process.env, ...(process.env.CONTRIBUTION_PROJECT_TOKEN
      ? { GH_TOKEN: process.env.CONTRIBUTION_PROJECT_TOKEN } : {}) },
  });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    const error = new Error(result.stderr.trim() || 'gh api failed');
    error.status = Number(result.stderr.match(/HTTP (\d{3})/)?.[1]);
    throw error;
  }
  return JSON.parse(result.stdout);
}

async function main() {
  const number = process.argv[2];
  if (process.argv.length !== 3 || !/^[1-9]\d*$/.test(number) || !Number.isSafeInteger(Number(number))) {
    throw new Error('Usage: node .github/scripts/dry-run-contribution-rules.cjs PR_NUMBER');
  }
  const get = path => api(['--method', 'GET', path]);
  const client = {
    rest: {
      pulls: { get: async ({ owner, repo, pull_number }) => ({ data: get(`repos/${owner}/${repo}/pulls/${pull_number}`) }) },
      issues: {
        get: async ({ owner, repo, issue_number }) => ({ data: get(`repos/${owner}/${repo}/issues/${issue_number}`) }),
        listLabelsOnIssue: async ({ owner, repo, issue_number }) => api([
          '--method', 'GET', '--paginate', '--slurp',
          `repos/${owner}/${repo}/issues/${issue_number}/labels?per_page=100`,
        ]).flat(),
      },
    },
    paginate: async (method, params) => method(params),
    graphql: async (query, variables) => {
      const response = api(['graphql', '--input', '-'], { query, variables });
      if (response.errors?.length) throw new Error(response.errors.map(error => error.message).join('\n'));
      return response.data;
    },
  };
  const core = {
    info: console.log, error: console.error,
    setFailed: () => { process.exitCode = 1; },
    summary: { addHeading() { return this; }, addTable() { return this; }, async write() {} },
  };
  const report = await check({
    github: client, projects: client, core, dryRun: true,
    context: { repo: { owner: 'zarf-dev', repo: 'zarf' }, payload: { pull_request: { number: Number(number) } } },
    projectNumber: process.env.CONTRIBUTION_PROJECT_NUMBER || '1',
  });
  if (!report.failures && report.results.some(row => row[1] === 'Violation')) process.exitCode = 2;
}

main().catch(error => { console.error(error.message); process.exitCode = 1; });
