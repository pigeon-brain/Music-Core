"""Independent clients' standard saved queues, separate from Core live leases."""
from alembic import op
import sqlalchemy as sa
revision='a93d257bc019'
down_revision='f621b983c412'
branch_labels=depends_on=None

def upgrade():
    op.create_table('subsonic_queues',sa.Column('user_id',sa.String(100),primary_key=True),
        sa.Column('entries',sa.JSON(),nullable=False),sa.Column('current',sa.String(36),nullable=True),
        sa.Column('position',sa.Integer(),nullable=False),sa.Column('client',sa.String(100),nullable=False),
        sa.Column('updated_at',sa.String(50),nullable=False))

def downgrade():
    op.drop_table('subsonic_queues')
