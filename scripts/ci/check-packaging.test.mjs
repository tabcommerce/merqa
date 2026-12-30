import { spawnSync } from 'node:child_process'
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { load, dump } from 'js-yaml'
import { check, checkRepositoryPackaging } from './check-packaging.mjs'

const read = path => readFileSync(new URL('../../' + path, import.meta.url), 'utf8')
const docker = read('packaging/docker/Dockerfile')
const compose = read('packaging/compose/compose.yaml')

test('packaging files pin versions, run as non-root and keep postgres private', () => {
  check(docker, compose)
  for (const [pattern, replacement] of [[/@sha256:[a-f0-9]{64}/, ''], [/USER .*/, 'USER 0'], [/qpdf=[^ ]+/, 'qpdf'], [/imagemagick-6\.q16=[^ ]+/, 'imagemagick-6.q16']]) {
    assert.throws(() => check(docker.replace(pattern, replacement), compose))
  }
  assert.throws(() => check(docker.replace('"merqa-server", "healthcheck"', '"curl", "http://localhost:8080/healthz"'), compose), /listener-aware/)
  for (const service of ['postgres', 'merqa']) {
    const changed = load(compose)
    changed.services[service].restart = 'on-failure'
    assert.throws(() => check(docker, dump(changed)), /restart policy/)
  }
  assert.throws(() => check(docker, compose.replace('services:\n  postgres:', 'services:\n  postgres:\n    ports: ["5432:5432"]')))
  assert.throws(() => check(docker, compose.replace(', "--ready"]', ']')), /readiness/)
})

test('store cgroup bounds process and thread count', () => {
  assert.equal(load(compose).services.merqa.pids_limit, 320)
})

test('store image and Compose probe once per minute after startup', () => {
  const instruction = docker.match(/^HEALTHCHECK (.+?) CMD /m)?.[1]
  assert.deepEqual(instruction?.split(/\s+/).sort(), [
    '--interval=60s', '--retries=3', '--start-period=30s', '--timeout=5s',
  ])
  const { postgres, merqa } = load(compose).services
  assert.equal(postgres.healthcheck.start_interval, '1s')
  const { healthcheck } = merqa
  assert.deepEqual(healthcheck, { test: ['CMD', 'merqa-server', 'healthcheck', '--ready'], interval: '60s', retries: 3, start_interval: '1s', start_period: '60s', timeout: '5s' })
})

test('release builds require verified components without private checkouts', () => {
  checkRepositoryPackaging()
  for (const from of ['COPY components/admin admin', 'COPY components/merqa-render /usr/local/bin/', 'COPY components/LICENSE ']) {
    assert.throws(() => check(docker.replace(from, ''), compose))
  }
  assert.throws(() => check(docker + '\nRUN go build ./services/server/cmd/merqa-render', compose))
})

test('native backup, move handoff and upgrade recovery run offline', () => {
  const result = spawnSync('python3', ['-B', '-m', 'unittest', 'discover', '-v', '-b', '-s', 'packaging/native', '-p', 'test_updates.py'], { encoding: 'utf8' })
  assert.ifError(result.error)
  assert.equal(result.status, 0, result.stderr)
  const passed = new Set(result.stderr.split('\n').flatMap(line => /^test_(\w+) \(.*\) \.\.\. ok$/.exec(line)?.[1] ?? []))
  for (const name of [
    'failed_recovery_cannot_be_cleared_by_a_timer',
    'schedule_cancel_upgrade',
    'auto_security_only',
    'authentic_fresh_release',
    'reject_inbox_injection_and_interruption',
    'compose_requires_trusted_project',
    'archive_bound_to_signed_digest',
    'private_uncached_atomic_delivery',
    'crash_cleanup_never_removes_a_live_or_unrelated_job',
    'publish_cannot_replace_an_existing_empty_directory',
    'detect_brief_worker_takeover_before_final_delivery',
    'real_export_child_sees_private_workspace_and_readable_descriptor',
    'automatic_upgrade_negotiates_archive_before_stop',
    'automatic_upgrade_preserves_legacy_format',
    'incompatible_automatic_upgrade_never_stops_service',
    'cancel_move_resumes_interrupted_start',
    'activation_status_survives_readiness_timeout',
    'abort_status_survives_readiness_timeout',
    'legacy_destination_without_recovery_state_only_offers_retry',
    'incoming_preflight_restores_local_database_state',
    'incoming_backup_preflight_and_abort',
    'abort_unselected_incoming_restore_preserves_stopped_service',
    'upgrade_preflight_fails_before_stop',
    'upgrade_checks_candidate_before_selection',
    'preflight_reads_back_selected_format_and_checks_space',
    'ordinary_backup_preserves_service_state',
    'final_snapshot_blocks_boot_updates_and_ordinary_start',
    'interrupted_snapshot_and_unproven_lease_stay_closed',
    'handoff_binds_receipt_and_forbids_rollback',
    'interrupted_handoff_only_reissues_to_same_receiver',
    'stripped_move_file_never_opens_final_zip',
    'final_fence_stops_expired_holder_and_only_cancel_reenables',
    'locked_native_witness_blocks_snapshot_despite_expired_lease',
    'cancel_after_login_commit_can_resume_without_granting_twice',
    'external_cluster_never_changes_login_authority',
    'interrupted_role_change_retries_without_losing_gate',
    'retry_restore_preserves_incoming_keys_after_restart',
    'mixed_generation_move_stays_closed',
    'destination_only_opens_on_explicit_handoff',
    'compose_backup_restores_both_asset_trees',
    'compose_interruption_after_first_write_only_recovers_forward',
    'compose_version_write_failure_precedes_start',
    'compose_timeout_never_downgrades_or_claims_success',
    'compose_decision_write_failure_restores_old_version',
    'compose_legacy_interruption_requires_reconciliation',
    'compose_candidate_validation_fails_before_cutover',
    'update_worker_pins_indexed_backup_and_probe',
    'native_interruption_after_first_write_recovers_forward',
    'native_version_write_failure_allows_only_previous_store',
    'native_manual_start_failure_keeps_new_database',
  ]) {
    assert.ok(passed.has(name), 'Missing or skipped test_' + name + '\n' + result.stderr)
  }
})
