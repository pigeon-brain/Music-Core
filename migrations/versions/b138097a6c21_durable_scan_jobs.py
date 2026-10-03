"""Durable scan job status, independent from the catalog transaction."""
from alembic import op
import sqlalchemy as sa

revision = 'b138097a6c21'
down_revision = '7759f5385ee6'
branch_labels = None
depends_on = None


def upgrade():
    op.create_table('scan_jobs',
        sa.Column('id', sa.String(36), primary_key=True),
        sa.Column('library_id', sa.String(36), sa.ForeignKey('libraries.id'), nullable=False),
        sa.Column('status', sa.String(30), nullable=False),
        sa.Column('created_at', sa.String(50), nullable=False),
        sa.Column('finished_at', sa.String(50), nullable=True),
        sa.Column('progress', sa.JSON(), nullable=False),
        sa.Column('error', sa.Text(), nullable=True))
    op.create_index('ix_scan_jobs_library_id', 'scan_jobs', ['library_id'])


def downgrade():
    op.drop_index('ix_scan_jobs_library_id', table_name='scan_jobs')
    op.drop_table('scan_jobs')
