<?php

declare(strict_types=1);

use Illuminate\Foundation\Testing\DatabaseMigrations;
use Illuminate\Support\Facades\Cache;
use Illuminate\Support\Facades\Queue;

uses(DatabaseMigrations::class);

test('fresh installations can persist database cache entries and acquire locks', function () {
    $cache = Cache::store('database');

    $cache->put('infrastructure-test', ['count' => 3], 60);
    $lock = $cache->lock('infrastructure-lock', 60);
    $competingLock = $cache->lock('infrastructure-lock', 60);

    expect($cache->get('infrastructure-test'))->toBe(['count' => 3]);
    expect($lock->get())->toBeTrue();
    expect($competingLock->get())->toBeFalse();
    expect($lock->release())->toBeTrue();
    expect($competingLock->get())->toBeTrue();
    $competingLock->release();
});

test('fresh installations can enqueue and reserve database jobs', function () {
    $queue = Queue::connection('database');
    $payload = '{"job":"infrastructure-test","data":{}}';

    $queue->pushRaw($payload, 'infrastructure-test');
    $job = $queue->pop('infrastructure-test');

    expect($job)->not->toBeNull();
    expect($job->getRawBody())->toBe($payload);
    expect($job->attempts())->toBe(1);
    $job->delete();
    expect($queue->size('infrastructure-test'))->toBe(0);
});

test('rerunning migrations preserves database cache entries, locks and queued jobs', function () {
    $cache = Cache::store('database');
    $queue = Queue::connection('database');
    $cache->put('existing-cache-entry', 'preserved', 60);
    $lock = $cache->lock('existing-lock', 60);
    expect($lock->get())->toBeTrue();
    $queue->pushRaw('{"job":"existing-job","data":{}}', 'existing-work');

    $this->artisan('migrate')->assertSuccessful();

    expect($cache->get('existing-cache-entry'))->toBe('preserved');
    expect($cache->lock('existing-lock', 60)->get())->toBeFalse();
    expect($queue->size('existing-work'))->toBe(1);
});
