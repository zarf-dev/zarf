// SPDX-License-Identifier: Apache-2.0

// Policy: a human PR needs at least one referenced issue assigned to its author
// with a nonempty status other than triage or accepted on the configured board.
// Bot authors are exempt. Additional issue/PR links never invalidate an issue
// that meets both requirements.
// Accepted body references: `#123`, `owner/repo#123`, or a GitHub `/issues/123` URL.
// HTML comments and code examples are ignored. Archived project items do not
// qualify. Additional assignees are allowed; status matching ignores case and
// surrounding whitespace. New statuses are allowed unless explicitly excluded.
//
// Reconciles only contribution-rules-violation, creating it if needed and removing
// it after correction. Policy violations are reported, not failed checks. Missing
// or inaccessible issues (REST 404) do not qualify; other verification errors
// fail the check without changing that PR's label. Bot PR labels are untouched.
// Local read-only entry point: node .github/scripts/dry-run-contribution-rules.cjs PR_NUMBER
// Tests: node --test .github/scripts/check-contribution-rules.test.cjs

const LABEL = 'contribution-rules-violation';

function statusAllowsPR(name) {
  const status = name?.trim().toLowerCase();
  return Boolean(status) && status !== 'triage' && status !== 'accepted';
}

function issueReferences(body, repository) {
  // Template comments and code examples are not statements of related issues.
  let fence = '';
  const text = (body || '')
    .replace(/<!--[\s\S]*?(?:-->|$)/g, '')
    .split('\n')
    .filter(line => {
      const marker = line.match(/^ {0,3}(`{3,}|~{3,})/);
      if (fence) {
        if (marker && marker[1][0] === fence[0] && marker[1].length >= fence.length &&
            !line.slice(marker[0].length).trim()) fence = '';
        return false;
      }
      if (marker) {
        fence = marker[1];
        return false;
      }
      return true;
    })
    .join('\n')
    .replace(/(?<!`)(`+)(?!`)[\s\S]*?(?<!`)\1(?!`)/g, '');
  const references = new Map();
  // Consume entire URLs so fragments in unrelated links cannot become #refs.
  const tokens = text.match(/https?:\/\/[^\s<>()\[\]]+|(?<![\w/.-])(?:[\w.-]+\/[\w.-]+)?#[1-9]\d*\b/gi) || [];
  for (const token of tokens) {
    let owner, repo, number;
    if (/^https?:/i.test(token)) {
      const match = token.replace(/[)\].,;!]+$/g, '').match(
        /^https:\/\/github\.com\/([\w.-]+)\/([\w.-]+)\/issues\/([1-9]\d*)(?:[?#].*)?$/i,
      );
      if (!match) continue;
      [, owner, repo, number] = match;
    } else {
      const match = token.match(/^(?:([\w.-]+)\/([\w.-]+))?#([1-9]\d*)$/);
      if (!match) continue;
      owner = match[1] || repository.owner;
      repo = match[2] || repository.repo;
      number = match[3];
    }
    number = Number(number);
    if (!Number.isSafeInteger(number)) continue;
    const key = `${owner}/${repo}#${number}`.toLowerCase();
    references.set(key, { owner, repo, issue_number: number });
  }
  return [...references.values()];
}

async function projectConfiguration(projects, owner, projectNumber) {
  if (!/^[1-9]\d*$/.test(projectNumber || '') || Number(projectNumber) > 2147483647) {
    throw new Error('Set CONTRIBUTION_PROJECT_NUMBER to the number in https://github.com/orgs/OWNER/projects/NUMBER');
  }
  const result = await projects.graphql(`
    query ContributionProject($owner: String!, $number: Int!) {
      organization(login: $owner) {
        projectV2(number: $number) {
          id
          closed
          field(name: "Status") {
            ... on ProjectV2SingleSelectField { options { name } }
          }
        }
      }
    }
  `, { owner, number: Number(projectNumber) });
  const project = result.organization?.projectV2;
  if (!project || project.closed || !Array.isArray(project.field?.options)) {
    throw new Error('The configured project must be accessible, open, and have a Status single-select field');
  }
  return project.id;
}

async function issueHasAllowedStatus(projects, issueId, projectId) {
  let cursor = null;
  do {
    const result = await projects.graphql(`
      query ContributionIssue($id: ID!, $cursor: String) {
        node(id: $id) {
          ... on Issue {
            projectItems(first: 100, after: $cursor, includeArchived: false) {
              nodes {
                project { id }
                fieldValueByName(name: "Status") {
                  ... on ProjectV2ItemFieldSingleSelectValue { name }
                }
              }
              pageInfo { hasNextPage endCursor }
            }
          }
        }
      }
    `, { id: issueId, cursor });
    const items = result.node?.projectItems;
    if (!items) throw new Error(`Cannot read project membership for issue ${issueId}`);
    for (const item of items.nodes) {
      if (item?.project.id === projectId) {
        return statusAllowsPR(item.fieldValueByName?.name);
      }
    }
    cursor = items.pageInfo.hasNextPage ? items.pageInfo.endCursor : null;
  } while (cursor);
  return false;
}

async function violationsFor(pr, repository, projects, projectId) {
  const references = issueReferences(pr.body, repository);
  if (!references.length) return ['The PR description must reference an issue.'];

  const violations = [];
  const errors = [];
  for (const reference of references) {
    const name = `${reference.owner}/${reference.repo}#${reference.issue_number}`;
    let issue;
    try {
      ({ data: issue } = await projects.rest.issues.get(reference));
    } catch (error) {
      if (error.status === 404) {
        violations.push(`${name} does not exist or is not accessible to the project credential.`);
      } else {
        errors.push(`${name}: ${error.message}`);
      }
      continue;
    }
    try {
      // Dependency PR links are context, not candidate issues or violations.
      if (issue.pull_request) continue;
      const assigned = issue.assignees.some(user => user.login.toLowerCase() === pr.user.login.toLowerCase());
      const statusAllowed = await issueHasAllowedStatus(projects, issue.node_id, projectId);
      if (assigned && statusAllowed) {
        // One issue must meet both conditions; additional links do not matter.
        return [];
      }
      if (!assigned) violations.push(`${name} must be assigned to the PR author.`);
      if (!statusAllowed) violations.push(`${name} must have a nonempty status other than Triage or Accepted on the configured project.`);
    } catch (error) {
      errors.push(`${name}: ${error.message}`);
    }
  }
  // An outage or permission error is not evidence of a policy violation.
  if (errors.length) throw new Error(errors.join('\n'));
  return violations.length ? violations : ['The PR description must reference an issue; pull request links do not count.'];
}

async function ensureViolationLabel(issues, repository) {
  const label = { ...repository, name: LABEL };
  try {
    await issues.getLabel(label);
    return;
  } catch (error) {
    if (error.status !== 404) throw error;
  }

  try {
    await issues.createLabel({
      ...label, color: 'B60205',
      description: 'No referenced issue has an eligible project status and is assigned to the PR author',
    });
  } catch (error) {
    if (error.status !== 422) throw error;
    // Another PR's run may have created the repository label in the meantime.
    try {
      await issues.getLabel(label);
    } catch (lookupError) {
      if (lookupError.status === 404) throw error;
      throw lookupError;
    }
  }
}

module.exports = async function checkContributionRules({ github, projects, context, core, projectNumber, dryRun = false }) {
  const repository = context.repo;
  const requested = context.payload.pull_request?.number || context.payload.inputs?.pull_request?.trim();
  if (requested && (!/^[1-9]\d*$/.test(String(requested)) || !Number.isSafeInteger(Number(requested)))) {
    throw new Error('pull_request must be a positive PR number');
  }
  const requestedPR = requested
    ? (await github.rest.pulls.get({ ...repository, pull_number: Number(requested) })).data : null;
  const exempt = pr => {
    core.info(`#${pr.number}: Exempt. Bot-authored PR.`);
    return [`#${pr.number}`, 'Exempt', 'Bot-authored PR.'];
  };
  // Bot PRs require neither an issue nor project credentials/configuration.
  if (requestedPR?.user.type === 'Bot') {
    return { results: [exempt(requestedPR)], failures: 0 };
  }
  // Check configuration before making any label changes, including on PRs
  // without issue references.
  const projectId = await projectConfiguration(projects, repository.owner, projectNumber);
  const numbers = requested ? [Number(requested)] : (await github.paginate(
    github.rest.pulls.list, { ...repository, state: 'open', per_page: 100 },
  )).map(pr => pr.number);

  let labelExists = false;
  const results = [];
  let failures = 0;
  for (const number of numbers) {
    try {
      // Fetch current data rather than trusting a delayed webhook or sweep list.
      const pr = requestedPR || (await github.rest.pulls.get({ ...repository, pull_number: number })).data;
      if (pr.state !== 'open') continue;
      if (pr.user.type === 'Bot') {
        results.push(exempt(pr));
        continue;
      }
      const violations = await violationsFor(pr, repository, projects, projectId);
      const target = { ...repository, issue_number: number };
      const labels = await github.paginate(github.rest.issues.listLabelsOnIssue, { ...target, per_page: 100 });
      const hasLabel = labels.some(label => label.name.toLowerCase() === LABEL);
      if (dryRun) {
        const action = violations.length ? (hasLabel ? 'keep' : 'add') : (hasLabel ? 'remove' : 'leave absent');
        core.info(`[dry run] PR #${number}: would ${action} ${LABEL}`);
      } else if (violations.length && !hasLabel) {
        if (!labelExists) {
          await ensureViolationLabel(github.rest.issues, repository);
          labelExists = true;
        }
        await github.rest.issues.addLabels({ ...target, labels: [LABEL] });
      } else if (!violations.length && hasLabel) {
        try {
          await github.rest.issues.removeLabel({ ...target, name: LABEL });
        } catch (error) {
          if (error.status !== 404) throw error;
        }
      }
      const status = violations.length ? 'Violation' : 'Compliant';
      const details = violations.join(' ') || 'A referenced issue has an eligible project status and is assigned to the PR author.';
      core.info(`#${number}: ${status}. ${details}`);
      results.push([`#${number}`, status, details]);
    } catch (error) {
      failures++;
      core.error(`Could not check PR #${number}; its label was not reconciled: ${error.message}`);
      results.push([`#${number}`, 'Unable to check', 'See workflow errors.']);
    }
  }
  await core.summary.addHeading('Contribution rules').addTable([
    [{ data: 'PR', header: true }, { data: 'Result', header: true }, { data: 'Details', header: true }],
    ...results,
  ]).write();
  if (failures) core.setFailed(`Could not check ${failures} pull request(s).`);
  return { results, failures };
};

module.exports.issueReferences = issueReferences;
