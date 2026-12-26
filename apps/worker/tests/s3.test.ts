import { describe, expect, it } from 'vitest';
import { isObjectNotFound } from '../src/s3.js';

describe('isObjectNotFound', () => {
  it('recognises a missing object', () => {
    expect(isObjectNotFound({ name: 'NoSuchKey', $metadata: { httpStatusCode: 404 } })).toBe(true);
    expect(isObjectNotFound({ name: 'NotFound' })).toBe(true);
    expect(isObjectNotFound({ $metadata: { httpStatusCode: 404 } })).toBe(true);
  });

  it('does not mistake a missing bucket or an outage for a missing object', () => {
    // Both would otherwise turn a deployment fault into a "baseline missing" verdict.
    expect(isObjectNotFound({ name: 'NoSuchBucket', $metadata: { httpStatusCode: 404 } })).toBe(false);
    expect(isObjectNotFound({ Code: 'NoSuchBucket', $metadata: { httpStatusCode: 404 } })).toBe(false);
    expect(isObjectNotFound({ name: 'TimeoutError' })).toBe(false);
    expect(isObjectNotFound({ $metadata: { httpStatusCode: 503 } })).toBe(false);
    expect(isObjectNotFound(new Error('connect ECONNREFUSED'))).toBe(false);
    expect(isObjectNotFound(undefined)).toBe(false);
  });
});
