"""Private, short-lived migration previews and idempotent apply receipts."""
from alembic import op
import sqlalchemy as sa

revision = 'e408b6d2f731'
down_revision = 'd397a0e50861'
branch_labels = depends_on = None


def upgrade():
    op.create_table('state_imports',
        sa.Column('id', sa.String(36), primary_key=True),
        sa.Column('user_id', sa.String(100), nullable=False),
        sa.Column('created_at', sa.String(50), nullable=False),
        sa.Column('status', sa.String(20), nullable=False),
        sa.Column('snapshot', sa.JSON(), nullable=False),
        sa.Column('result', sa.JSON(), nullable=True))
    op.create_index('ix_state_imports_user_id', 'state_imports', ['user_id'])


def downgrade():
    op.drop_table('state_imports')
