import {
  S3Client,
  PutObjectCommand,
  GetObjectCommand,
} from '@aws-sdk/client-s3';

/** True when S3/MinIO answered that the object does not exist (as opposed to being unreachable). */
export function isObjectNotFound(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false;
  const e = err as { name?: string; Code?: string; $metadata?: { httpStatusCode?: number } };
  // A missing bucket is also a 404, but it is a deployment fault, not a missing baseline.
  if (e.name === 'NoSuchBucket' || e.Code === 'NoSuchBucket') return false;
  return e.name === 'NoSuchKey' || e.Code === 'NoSuchKey' || e.name === 'NotFound' || e.$metadata?.httpStatusCode === 404;
}

export class ArtifactStorage {
  private readonly client: S3Client;
  private readonly bucket: string;

  constructor(params: {
    endpoint: string;
    accessKey: string;
    secretKey: string;
    bucket: string;
  }) {
    this.bucket = params.bucket;
    this.client = new S3Client({
      region: 'us-east-1',
      endpoint: params.endpoint,
      forcePathStyle: true,
      credentials: {
        accessKeyId: params.accessKey,
        secretAccessKey: params.secretKey,
      },
    });
  }

  async putBuffer(key: string, body: Buffer, contentType: string): Promise<void> {
    await this.client.send(
      new PutObjectCommand({
        Bucket: this.bucket,
        Key: key,
        Body: body,
        ContentType: contentType,
      }),
    );
  }

  async getBuffer(key: string): Promise<Buffer> {
    const res = await this.client.send(
      new GetObjectCommand({
        Bucket: this.bucket,
        Key: key,
      }),
    );
    const bytes = await res.Body?.transformToByteArray();
    if (!bytes) {
      throw new Error(`Empty S3 body for ${key}`);
    }
    return Buffer.from(bytes);
  }
}
