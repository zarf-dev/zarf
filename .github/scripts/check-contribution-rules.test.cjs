// SPDX-License-Identifier: Apache-2.0

const assert = require('node:assert/strict');
const { test } = require('node:test');
const check = require('./check-contribution-rules.cjs');

const repository = { owner: 'zarf-dev', repo: 'zarf' };
const label = 'contribution-rules-violation';
const apiError = status => Object.assign(new Error(`HTTP ${status}`), { status });
const item = (status = 'Ready', project = 'board') => ({
  project: { id: project }, fieldValueByName: status ? { name: status } : null,
});
const page = (nodes, next = null) => ({ nodes, pageInfo: { hasNextPage: !!next, endCursor: next } });
const issue = (number = 42, assignees = ['alice']) => ({
  node_id: `issue-${number}`, assignees: assignees.map(login => ({ login })),
});
const pull = (number = 101, body = 'Fixes #42', author = 'alice') => ({
  number, body, state: 'open', user: { login: author },
});

for (const [name, body, expected] of [
  ['local issue', 'Fixes #42', [{ ...repository, issue_number: 42 }]],
  ['non-closing reference', 'Relates to #42', [{ ...repository, issue_number: 42 }]],
  ['qualified issue', 'Related: other/repo#7', [{ owner: 'other', repo: 'repo', issue_number: 7 }]],
  ['issue URL', '[issue](https://github.com/zarf-dev/zarf/issues/42)', [{ ...repository, issue_number: 42 }]],
  ['URL fragment', 'https://github.com/zarf-dev/zarf/issues/42#issuecomment-1', [{ ...repository, issue_number: 42 }]],
  ['case-insensitive deduplication', '#42 ZARF-DEV/ZARF#42 https://github.com/zarf-dev/zarf/issues/42', [{ ...repository, issue_number: 42 }]],
  ['template placeholders', 'Fixes #\n<!-- or -->\nRelates to #', []],
  ['empty body', null, []],
  ['template comment', '<!-- Fixes #42 -->', []],
  ['unclosed comment', '<!-- Fixes #42', []],
  ['fenced example', '```md\nFixes #42\n```', []],
  ['tilde example', '~~~md\nFixes #42\n~~~', []],
  ['inline example', 'Use `Fixes #42`.', []],
  ['multiple backtick code span', 'Use ``Fixes #42``.', []],
  ['nested fence example', '````md\n```\n#42\n```\n````', []],
  ['unclosed fence', '```md\n#42', []],
  ['issue after example', '~~~md\n#43\n~~~\nFixes #42', [{ ...repository, issue_number: 42 }]],
  ['PR URL', 'https://github.com/zarf-dev/zarf/pull/42', []],
  ['another host', 'https://example.com/zarf-dev/zarf/issues/42?ref=#9', []],
  ['another path', 'https://github.com/zarf-dev/zarf/blob/main/file#42', []],
  ['foreign reference is not local', 'different/project#7', [{ owner: 'different', repo: 'project', issue_number: 7 }]],
  ['unsafe number', '#99999999999999999999999999', []],
]) {
  test(`references: ${name}`, () => {
    assert.deepEqual(check.issueReferences(body, repository), expected);
  });
}

function harness() {
  const state = {
    prs: [pull()],
    issues: new Map([['zarf-dev/zarf#42', issue()]]),
    pages: new Map([['issue-42', [page([item()])]]]),
    labels: new Map([[101, []]]),
    project: { id: 'board', closed: false, field: { options: [{ name: 'Ready' }] } },
    labelExists: true,
    mutations: [],
    reads: [],
    errors: [],
    failed: [],
    summaries: [],
  };
  const github = {
    rest: {
      pulls: {
        list: async params => {
          assert.deepEqual(params, { ...repository, state: 'open', per_page: 100 });
          return state.prs.map(pr => ({ number: pr.number }));
        },
        get: async ({ pull_number }) => ({ data: state.prs.find(pr => pr.number === pull_number) }),
      },
      issues: {
        listLabelsOnIssue: async ({ issue_number }) => (state.labels.get(issue_number) || []).map(name => ({ name })),
        getLabel: async () => {
          if (!state.labelExists) throw apiError(404);
          return { data: { name: label } };
        },
        createLabel: async params => {
          state.labelExists = true;
          state.mutations.push(['create', params]);
        },
        addLabels: async params => {
          state.mutations.push(['add', params]);
          state.labels.set(params.issue_number, [...(state.labels.get(params.issue_number) || []), ...params.labels]);
        },
        removeLabel: async params => {
          state.mutations.push(['remove', params]);
          if (state.removeError) throw state.removeError;
          state.labels.set(params.issue_number, state.labels.get(params.issue_number).filter(name => name !== params.name));
        },
      },
    },
    paginate: async (method, params) => method(params),
  };
  const projects = {
    rest: { issues: { get: async ({ owner, repo, issue_number }) => {
      const key = `${owner}/${repo}#${issue_number}`;
      state.reads.push(key);
      const data = state.issues.get(key);
      if (!data) throw apiError(404);
      if (data instanceof Error) throw data;
      return { data };
    } } },
    graphql: async (query, params) => {
      if (query.includes('query ContributionProject')) {
        assert.deepEqual(params, { owner: repository.owner, number: 3 });
        if (state.projectError) throw state.projectError;
        return { organization: { projectV2: state.project } };
      }
      assert.match(query, /includeArchived: false/);
      state.reads.push([params.id, params.cursor]);
      if (state.issueProjectError) throw state.issueProjectError;
      const pages = state.pages.get(params.id);
      return { node: pages ? { projectItems: pages[Number(params.cursor) || 0] } : null };
    },
  };
  const core = {
    info: () => {},
    error: message => state.errors.push(message),
    setFailed: message => state.failed.push(message),
    summary: {
      addHeading: () => core.summary,
      addTable: table => { state.summaries.push(table); return core.summary; },
      write: async () => {},
    },
  };
  const options = {
    github, projects, core, projectNumber: '3',
    context: { repo: repository, payload: { pull_request: { number: 101 } } },
  };
  return { state, options, run: () => check(options) };
}

for (const [name, setup] of [
  ['no issue reference', h => { h.state.prs[0].body = 'No issue yet'; }],
  ['missing issue', h => { h.state.issues.clear(); }],
  ['referenced PR', h => { h.state.issues.get('zarf-dev/zarf#42').pull_request = {}; }],
  ['unassigned issue', h => { h.state.issues.set('zarf-dev/zarf#42', issue(42, [])); }],
  ['wrong assignee', h => { h.state.issues.set('zarf-dev/zarf#42', issue(42, ['bob'])); }],
  ['not Ready', h => { h.state.pages.set('issue-42', [page([item('Triage')])]); }],
  ['missing project status', h => { h.state.pages.set('issue-42', [page([item(null)])]); }],
  ['not on project', h => { h.state.pages.set('issue-42', [page([])]); }],
  ['Ready on another board', h => { h.state.pages.set('issue-42', [page([item('Ready', 'other')])]); }],
  ['draft PR', h => { h.state.prs[0].draft = true; h.state.prs[0].body = ''; }],
  ['maintainer PR', h => { h.state.prs[0].author_association = 'MEMBER'; h.state.prs[0].body = ''; }],
  ['conditions on different issues', h => {
    h.state.prs[0].body = 'Relates to #42 and #43';
    h.state.issues.set('zarf-dev/zarf#42', issue(42, ['bob']));
    h.state.issues.set('zarf-dev/zarf#43', issue(43));
    h.state.pages.set('issue-43', [page([item('Triage')])]);
  }],
]) {
  test(`labels violation: ${name}`, async () => {
    const h = harness();
    setup(h);
    await h.run();
    assert.deepEqual(h.state.mutations, [['add', { ...repository, issue_number: 101, labels: [label] }]]);
    assert.deepEqual(h.state.failed, []);
    assert.equal(h.state.summaries[0][1][1], 'Violation');
  });
}

test('removes only the violation label when a PR complies', async () => {
  const h = harness();
  h.state.labels.set(101, ['needs-tests', label]);
  await h.run();
  assert.deepEqual(h.state.mutations, [['remove', { ...repository, issue_number: 101, name: label }]]);
  assert.deepEqual(h.state.labels.get(101), ['needs-tests']);
});

test('does not change labels on a compliant PR without the violation label', async () => {
  const h = harness();
  await h.run();
  assert.deepEqual(h.state.mutations, []);
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
});

test('does not add a duplicate violation label', async () => {
  const h = harness();
  h.state.labels.set(101, [label]);
  h.state.prs[0].body = '';
  await h.run();
  assert.deepEqual(h.state.mutations, []);
});

test('creates the label only when it is needed', async () => {
  const h = harness();
  h.state.labelExists = false;
  await h.run();
  assert.deepEqual(h.state.mutations, []);
  h.state.prs[0].body = '';
  await h.run();
  assert.deepEqual(h.state.mutations.map(([operation]) => operation), ['create', 'add']);
  assert.equal(h.state.mutations[0][1].name, label);
});

test('adds the violation label when another run creates it first', async () => {
  const h = harness();
  h.state.labelExists = false;
  h.state.prs[0].body = '';
  h.options.github.rest.issues.createLabel = async () => {
    h.state.labelExists = true;
    throw apiError(422);
  };

  const result = await h.run();

  assert.equal(result.failures, 0);
  assert.deepEqual(h.state.labels.get(101), [label]);
});

test('fails the check if label creation is rejected and the label is still missing', async () => {
  const h = harness();
  h.state.labelExists = false;
  h.state.prs[0].body = '';
  h.options.github.rest.issues.createLabel = async () => { throw apiError(422); };

  const result = await h.run();

  assert.equal(result.failures, 1);
  assert.deepEqual(h.state.mutations, []);
});

test('accepts the author among multiple assignees, ignoring login case', async () => {
  const h = harness();
  h.state.issues.set('zarf-dev/zarf#42', issue(42, ['bob', 'ALICE']));
  await h.run();
  assert.deepEqual(h.state.mutations, []);
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
});

test('accepts lowercase ready from the contribution policy and removes the violation label', async () => {
  const h = harness();
  h.state.project.field.options = [{ name: 'ready' }];
  h.state.pages.set('issue-42', [page([item('ready')])]);
  h.state.labels.set(101, [label]);
  await h.run();
  assert.deepEqual(h.state.mutations, [['remove', { ...repository, issue_number: 101, name: label }]]);
  assert.deepEqual(h.state.failed, []);
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
});

test('accepts an issue from another repository on the configured board', async () => {
  const h = harness();
  h.state.prs[0].body = 'Relates to zarf-dev/community#42';
  h.state.issues.set('zarf-dev/community#42', issue());
  await h.run();
  assert.deepEqual(h.state.mutations, []);
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
});

test('accepts any one qualifying issue, even after an unrelated API failure', async () => {
  const h = harness();
  h.state.prs[0].body = 'Relates to #43 and #42';
  h.state.issues.set('zarf-dev/zarf#43', apiError(503));
  await h.run();
  assert.deepEqual(h.state.mutations, []);
  assert.deepEqual(h.state.failed, []);
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
});

test('follows issue project membership pagination', async () => {
  const h = harness();
  h.state.pages.set('issue-42', [page([item('Ready', 'other')], '1'), page([item()])]);
  await h.run();
  assert.ok(h.state.reads.some(read => Array.isArray(read) && read[1] === '1'));
  assert.deepEqual(h.state.mutations, []);
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
});

for (const [name, setup] of [
  ['missing board number', h => { h.options.projectNumber = ''; }],
  ['invalid board number', h => { h.options.projectNumber = '3; echo bad'; }],
  ['board number outside GraphQL Int range', h => { h.options.projectNumber = '2147483648'; }],
  ['inaccessible board', h => { h.state.project = null; }],
  ['closed board', h => { h.state.project.closed = true; }],
  ['missing Status field', h => { h.state.project.field = null; }],
  ['Status is not a single-select field', h => { h.state.project.field = {}; }],
  ['project API failure', h => { h.state.projectError = apiError(403); }],
  ['invalid manual PR input', h => {
    h.options.context.payload = { inputs: { pull_request: '1; echo bad' } };
  }],
  ['unsafe manual PR number', h => {
    h.options.context.payload = { inputs: { pull_request: '9999999999999999999' } };
  }],
]) {
  test(`configuration error preserves all labels: ${name}`, async () => {
    const h = harness();
    h.state.prs[0].body = '';
    setup(h);
    await assert.rejects(h.run());
    assert.deepEqual(h.state.mutations, []);
  });
}

for (const [name, setup] of [
  ['issue permission error', h => { h.state.issues.set('zarf-dev/zarf#42', apiError(403)); }],
  ['rate limit', h => { h.state.issues.set('zarf-dev/zarf#42', apiError(429)); }],
  ['issue server error', h => { h.state.issues.set('zarf-dev/zarf#42', apiError(503)); }],
  ['project membership server error', h => { h.state.issueProjectError = apiError(503); }],
  ['project membership 404 is not a missing issue', h => { h.state.issueProjectError = apiError(404); }],
  ['missing issue project data', h => { h.state.pages.clear(); }],
]) {
  test(`verification error preserves the PR label: ${name}`, async () => {
    for (const labels of [[], [label]]) {
      const h = harness();
      h.state.labels.set(101, labels);
      setup(h);
      await h.run();
      assert.deepEqual(h.state.mutations, []);
      assert.equal(h.state.failed.length, 1);
      assert.equal(h.state.errors.length, 1);
      assert.equal(h.state.summaries[0][1][1], 'Unable to check');
    }
  });
}

for (const [name, payload] of [
  ['schedule', {}],
  ['issue assignment', { issue: { number: 42 }, action: 'assigned' }],
  ['manual sweep', { inputs: { pull_request: '' } }],
]) {
  test(`sweep checks all PRs and continues after an API failure: ${name}`, async () => {
    const h = harness();
    h.options.context.payload = payload;
    h.state.prs = [pull(101, '#43'), pull(102, ''), pull(103)];
    h.state.issues.set('zarf-dev/zarf#43', apiError(503));
    h.state.labels.set(103, [label]);
    await h.run();
    assert.deepEqual(h.state.mutations.map(([operation, params]) => [operation, params.issue_number]), [
      ['add', 102], ['remove', 103],
    ]);
    assert.equal(h.state.failed.length, 1);
    assert.equal(h.state.summaries[0].length, 4);
  });
}

test('manual PR selection checks only the requested PR', async () => {
  const h = harness();
  h.options.context.payload = { inputs: { pull_request: ' 102 ' } };
  h.state.prs.push(pull(102, ''));
  await h.run();
  assert.deepEqual(h.state.mutations, [['add', { ...repository, issue_number: 102, labels: [label] }]]);
});

test('uses current PR data, not the webhook body or author', async () => {
  const h = harness();
  h.options.context.payload.pull_request = pull(101, '', 'someone-else');
  await h.run();
  assert.equal(h.state.summaries[0][1][1], 'Compliant');
  assert.deepEqual(h.state.mutations, []);
});

test('ignores a PR that closed before it was checked', async () => {
  const h = harness();
  h.state.prs[0].state = 'closed';
  await h.run();
  assert.deepEqual(h.state.mutations, []);
  assert.deepEqual(h.state.reads, []);
});

test('tolerates concurrent removal of the violation label', async () => {
  const h = harness();
  h.state.labels.set(101, [label]);
  h.state.removeError = apiError(404);
  await h.run();
  assert.deepEqual(h.state.failed, []);
});

for (const [name, body, labels, expected] of [
  ['would add', '', [], 'Violation'],
  ['would remove', 'Fixes #42', [label], 'Compliant'],
  ['would keep', '', [label], 'Violation'],
  ['would leave absent', 'Fixes #42', [], 'Compliant'],
]) {
  test(`dry run ${name} reports results without any label writes`, async () => {
    const h = harness();
    h.options.dryRun = true;
    h.state.prs[0].body = body;
    h.state.labels.set(101, labels);
    h.state.labelExists = false;
    for (const method of ['createLabel', 'addLabels', 'removeLabel']) {
      h.options.github.rest.issues[method] = async () => { throw new Error('Unexpected write'); };
    }
    const report = await h.run();
    assert.equal(report.results[0][1], expected);
    assert.equal(report.failures, 0);
    assert.deepEqual(h.state.mutations, []);
    assert.deepEqual(h.state.labels.get(101), labels);
  });
}

for (const login of ['dependabot[bot]', 'future-app[bot]']) {
  test(`exempts ${login} without reading project configuration`, async () => {
    const h = harness();
    h.state.prs[0] = pull(101, '', login);
    h.state.prs[0].user.type = 'Bot';
    h.state.projectError = apiError(403);
    h.options.projectNumber = '';
    const report = await h.run();
    assert.equal(report.results[0][1], 'Exempt');
    assert.equal(report.failures, 0);
    assert.deepEqual(h.state.mutations, []);
    assert.deepEqual(h.state.reads, []);
  });
}

for (const body of [
  'https://example.com/docs\nFixes #42',
  '[docs](https://example.com/docs)[issue](https://github.com/zarf-dev/zarf/issues/42)',
  'Fixes #42\nhttps://github.com/other/repo/pull/7',
  'Relates to #43 and #42',
  'Relates to #42 and #43',
  'Related: https://github.com/other/repo/issues/43\nFixes #42',
  'Fixes #42\nRelated: https://github.com/other/repo/issues/43',
]) {
  test(`one qualifying issue passes with other references: ${body}`, async () => {
    const h = harness();
    h.state.prs[0].body = body;
    h.state.issues.set('zarf-dev/zarf#43', issue(43, ['someone-else']));
    h.state.labels.set(101, [label]);
    const report = await h.run();
    assert.equal(report.results[0][1], 'Compliant');
    assert.equal(report.failures, 0);
    assert.deepEqual(h.state.mutations, [['remove', { ...repository, issue_number: 101, name: label }]]);
  });
}

test('a bot event actor does not exempt a human PR author', async () => {
  const h = harness();
  h.options.context.actor = 'dependabot[bot]';
  h.state.prs[0].body = '';
  h.state.prs[0].user.type = 'User';
  const report = await h.run();
  assert.equal(report.results[0][1], 'Violation');
});

test('reports both unmet issue requirements without treating a PR dependency as a violation', async () => {
  const h = harness();
  h.options.dryRun = true;
  h.state.prs[0].body = 'Depends on [zarf-dev/actions#5](https://github.com/zarf-dev/actions/pull/5).\nFixes #5714';
  h.state.issues.set('zarf-dev/actions#5', { ...issue(5), pull_request: {} });
  h.state.issues.set('zarf-dev/zarf#5714', issue(5714, []));
  h.state.pages.set('issue-5714', [page([item('Triage')])]);
  const report = await h.run();
  assert.deepEqual(report.results, [['#101', 'Violation',
    'zarf-dev/zarf#5714 must be assigned to the PR author. zarf-dev/zarf#5714 must have a nonempty status other than Triage or Accepted on the configured project.',
  ]]);
  assert.equal(report.failures, 0);
  assert.deepEqual(h.state.mutations, []);
});

test('accepts In Progress and removes the label even when the board has no Ready option', async () => {
  const h = harness();
  h.state.project.field.options = [{ name: 'In Progress' }];
  h.state.pages.set('issue-42', [page([item('In Progress')])]);
  h.state.labels.set(101, [label]);
  const report = await h.run();
  assert.equal(report.results[0][1], 'Compliant');
  assert.equal(report.failures, 0);
  assert.deepEqual(h.state.mutations, [['remove', { ...repository, issue_number: 101, name: label }]]);
});

for (const [status, allowed] of [
  ['Ready', true],
  ['In Progress', true],
  ['Blocked', true],
  ['Done', true],
  ['Review', true],
  ['  bLoCkEd  ', true],
  ['Triage', false],
  ['Accepted', false],
  ['  tRiAgE  ', false],
  ['  aCcEpTeD  ', false],
  [null, false],
  ['', false],
  ['   ', false],
]) {
  test(`project status ${JSON.stringify(status)} ${allowed ? 'allows the PR and clears its label' : 'requires the violation label'}`, async () => {
    const h = harness();
    if (status?.trim()) h.state.project.field.options = [{ name: status }];
    h.state.pages.set('issue-42', [page([item(status)])]);
    h.state.labels.set(101, allowed ? [label] : []);
    const report = await h.run();
    assert.equal(report.results[0][1], allowed ? 'Compliant' : 'Violation');
    assert.equal(report.failures, 0);
    assert.deepEqual(h.state.mutations, allowed
      ? [['remove', { ...repository, issue_number: 101, name: label }]]
      : [['add', { ...repository, issue_number: 101, labels: [label] }]]);
  });
}

test('a Done issue must still be assigned to the PR author', async () => {
  const h = harness();
  h.state.issues.set('zarf-dev/zarf#42', issue(42, ['someone-else']));
  h.state.pages.set('issue-42', [page([item('Done')])]);
  const report = await h.run();
  assert.equal(report.results[0][1], 'Violation');
  assert.equal(report.results[0][2], 'zarf-dev/zarf#42 must be assigned to the PR author.');
});

test('a qualifying Blocked issue passes despite another issue still in Accepted', async () => {
  const h = harness();
  h.state.prs[0].body = 'Relates to #42 and #43';
  h.state.pages.set('issue-42', [page([item('Accepted')])]);
  h.state.issues.set('zarf-dev/zarf#43', issue(43));
  h.state.pages.set('issue-43', [page([item('Blocked')])]);
  h.state.labels.set(101, [label]);
  const report = await h.run();
  assert.equal(report.results[0][1], 'Compliant');
  assert.equal(report.failures, 0);
  assert.deepEqual(h.state.mutations, [['remove', { ...repository, issue_number: 101, name: label }]]);
});
